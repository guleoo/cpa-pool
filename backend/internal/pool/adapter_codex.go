package pool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	codexUsageURL        = "https://chatgpt.com/backend-api/wham/usage"
	codexResetCreditsURL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
)

type CodexAdapter struct{}

func NewCodexAdapter() *CodexAdapter { return &CodexAdapter{} }

func (a *CodexAdapter) Provider() string  { return "codex" }
func (a *CodexAdapter) Aliases() []string { return []string{"openai", "openai-codex"} }

func (a *CodexAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
		ModelConfig:      true,
		Subscription:     true,
		ResetCredits:     true,
	}
}

func (a *CodexAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	res := baseCredentialNormalize("codex", a.Capabilities(), raw)
	res.RouteProvider = "codex"
	return res
}

func (a *CodexAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}

func (a *CodexAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "codex", "openai", "openai-codex")
}

func (a *CodexAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	t := baseCredentialRouteTarget(res, planID, planName, remainingUSD)
	t.Provider = "codex"
	return t
}

func (a *CodexAdapter) codexHeaders(res PoolResource) map[string]string {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"Accept":        "application/json",
	}
	if res.Metadata != nil {
		if acctID := mapText(res.Metadata, "account_id", "chatgpt_account_id"); acctID != "" {
			headers["Chatgpt-Account-Id"] = acctID
		}
	}
	return headers
}

func (a *CodexAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return nil, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       codexUsageURL,
		Headers:   a.codexHeaders(res),
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("codex usage returned HTTP %d", resp.StatusCode)
	}
	return parseCodexWhamWindows(resp.Body), nil
}

func (a *CodexAdapter) ResetQuota(ctx context.Context, gw CPAGateway, res PoolResource, opts map[string]any) (QuotaResetResult, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaResetResult{}, fmt.Errorf("missing auth_index for codex quota reset")
	}
	headers := a.codexHeaders(res)
	if idemKey := mapText(opts, "idempotency_key"); idemKey != "" {
		headers["Idempotency-Key"] = idemKey
	} else {
		var buf [16]byte
		_, _ = rand.Read(buf[:])
		headers["Idempotency-Key"] = hex.EncodeToString(buf[:])
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodPost,
		URL:       codexResetCreditsURL,
		Headers:   headers,
		Data:      "{}",
	})
	if err != nil {
		return QuotaResetResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QuotaResetResult{}, fmt.Errorf("codex reset credits returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(resp.Body)))
	}
	// Clear CPA's internal cooldown after successful upstream reset.
	_ = gw.ClearRoutingCooldown(ctx, res.RouteAuthIndex)
	var data map[string]any
	_ = json.Unmarshal(resp.Body, &data)
	return QuotaResetResult{
		Success: true,
		Message: "codex rate limit reset credits consumed",
		Data:    data,
	}, nil
}

func parseCodexWhamWindows(body []byte) []ObservedWindow {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	rl, _ := raw["rate_limit"].(map[string]any)
	if rl == nil {
		return nil
	}
	var out []ObservedWindow
	for _, spec := range []struct {
		field         string
		defaultKey    string
		defaultLabel  string
		defaultPeriod int64
	}{
		{"primary_window", Window5h, "5h", FiveHourPeriodSeconds},
		{"secondary_window", WindowWeekly, "weekly", WeeklyPeriodSeconds},
	} {
		win, ok := rl[spec.field].(map[string]any)
		if !ok || win == nil {
			continue
		}
		used, okUsed := mapFloat(win["used_percent"])
		if !okUsed {
			continue
		}
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		rem := RoundUSD(100-used, 4)
		period := mapInt64(win["limit_window_seconds"])
		if period <= 0 {
			period = spec.defaultPeriod
		}
		wKey := ClassifyWindowKey(period, spec.defaultLabel, spec.field)
		if wKey == "" {
			wKey = spec.defaultKey
		}
		resetMS := parseTimeMS(win["reset_at"])
		cycleStart := int64(0)
		if resetMS > 0 && period > 0 {
			cycleStart = resetMS - period*1000
		}
		out = append(out, ObservedWindow{
			WindowKey:        wKey,
			WindowLabel:      spec.defaultLabel,
			RemainingPercent: rem,
			UsedPercent:      RoundUSD(used, 4),
			PeriodSeconds:    period,
			CycleStartMS:     cycleStart,
			CycleEndMS:       resetMS,
			ResetAtMS:        resetMS,
			Raw:              win,
		})
	}
	return out
}
