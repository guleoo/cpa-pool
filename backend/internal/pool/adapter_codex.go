package pool

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

const (
	codexUsageURL        = "https://chatgpt.com/backend-api/wham/usage"
	codexResetCreditsURL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	codexUserAgent       = "codex-tui/0.149.1 (Mac OS 26.5.2; arm64) iTerm.app/3.6.11 (codex-tui; 0.149.1)"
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

func extractCodexAccountID(raw map[string]any) (string, bool) {
	candidates := map[string]bool{}
	invalid := false
	var visit func(any, int)
	visit = func(value any, depth int) {
		if depth > 8 || value == nil {
			return
		}
		object, ok := value.(map[string]any)
		if !ok {
			if token, ok := value.(string); ok {
				parts := strings.Split(token, ".")
				if len(parts) == 3 {
					if decoded, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
						var payload map[string]any
						if json.Unmarshal(decoded, &payload) == nil {
							visit(payload, depth+1)
						}
					}
				}
			}
			return
		}
		for _, key := range []string{"chatgpt_account_id", "chatgptAccountId", "account_id", "accountId"} {
			val, exists := object[key]
			if !exists || val == nil {
				continue
			}
			switch v := val.(type) {
			case string:
				if id := strings.Trim(v, " "); id != "" {
					candidates[id] = true
				}
			case float64:
				if !math.IsNaN(v) && !math.IsInf(v, 0) {
					candidates[strconv.FormatFloat(v, 'f', -1, 64)] = true
				} else {
					invalid = true
				}
			default:
				invalid = true
			}
		}
		for _, key := range []string{"id_token", "idToken", "metadata", "attributes", "https://api.openai.com/auth"} {
			if nested, ok := object[key]; ok {
				visit(nested, depth+1)
			}
		}
	}
	visit(raw, 0)
	if invalid || len(candidates) > 1 {
		return "", true
	}
	for id := range candidates {
		return id, false
	}
	return "", false
}

func (a *CodexAdapter) resolveCodexHeaders(ctx context.Context, gw CPAGateway, res PoolResource) (map[string]string, error) {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"Accept":        "application/json",
		"User-Agent":    codexUserAgent,
	}
	if res.Metadata != nil {
		if conflict, _ := res.Metadata["account_id_conflict"].(bool); conflict {
			return nil, errors.New("凭证工作区身份不明确，请刷新后重试")
		}
		if acctID := mapText(res.Metadata, "account_id", "chatgpt_account_id"); acctID != "" {
			headers["Chatgpt-Account-Id"] = acctID
			return headers, nil
		}
	}
	if gw != nil && strings.TrimSpace(res.RouteCredentialName) != "" {
		if fileBody, err := gw.DownloadAuthFile(ctx, res.RouteCredentialName); err == nil && len(fileBody) > 0 {
			var detail map[string]any
			if json.Unmarshal(fileBody, &detail) == nil && detail != nil {
				if acctID, conflict := extractCodexAccountID(detail); conflict {
					return nil, errors.New("凭证工作区身份不明确，请刷新后重试")
				} else if acctID != "" {
					headers["Chatgpt-Account-Id"] = acctID
				}
			}
		}
	}
	return headers, nil
}

func (a *CodexAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	headers, err := a.resolveCodexHeaders(ctx, gw, res)
	if err != nil {
		return QuotaObservation{}, err
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       codexUsageURL,
		Headers:   headers,
	})
	if err != nil {
		return QuotaObservation{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QuotaObservation{}, fmt.Errorf("额度查询失败（HTTP %d）", resp.StatusCode)
	}
	var decoded any
	if err := json.Unmarshal(resp.Body, &decoded); err != nil {
		return QuotaObservation{}, errors.New("额度响应不是 JSON")
	}
	return QuotaObservation{
		Windows: parseCodexWhamWindows(resp.Body),
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}

func (a *CodexAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}

func (a *CodexAdapter) ResetQuota(ctx context.Context, gw CPAGateway, res PoolResource, opts map[string]any) (QuotaResetResult, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaResetResult{}, fmt.Errorf("missing auth_index for codex quota reset")
	}
	headers, err := a.resolveCodexHeaders(ctx, gw, res)
	if err != nil {
		return QuotaResetResult{}, err
	}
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
	var out []ObservedWindow
	appendRateLimit := func(rl map[string]any, prefix, keyPrefix string, scope map[string]any) {
		if rl == nil {
			return
		}
		for _, spec := range []struct {
			field         string
			defaultKey    string
			defaultLabel  string
			defaultPeriod int64
		}{
			{"primary_window", Window5h, "five_hour", FiveHourPeriodSeconds},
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
			used = clampPercent(used)
			rem := RoundUSD(100-used, 4)
			period := mapInt64(win["limit_window_seconds"])
			if period <= 0 {
				period = spec.defaultPeriod
			}
			baseKey := ClassifyWindowKey(period, spec.defaultLabel, spec.field)
			if baseKey == "" {
				baseKey = spec.defaultKey
			}
			wKey := baseKey
			if keyPrefix != "" {
				wKey = keyPrefix + ":" + baseKey
			}
			label := spec.defaultLabel
			switch period {
			case FiveHourPeriodSeconds:
				label = "five_hour"
			case DailyPeriodSeconds:
				label = "daily"
			case WeeklyPeriodSeconds:
				label = "weekly"
			}
			resetMS := parseTimeMS(win["reset_at"])
			cycleStart := int64(0)
			if resetMS > 0 && period > 0 {
				cycleStart = resetMS - period*1000
			}
			out = append(out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      label,
				ProviderWindowID: prefix + " / " + spec.field,
				ModelScope:       cloneScopeMap(scope),
				RemainingPercent: rem,
				UsedPercent:      RoundUSD(used, 4),
				PeriodSeconds:    period,
				CycleStartMS:     cycleStart,
				CycleEndMS:       resetMS,
				ResetAtMS:        resetMS,
				Raw:              win,
			})
		}
	}

	if rl, ok := raw["rate_limit"].(map[string]any); ok {
		appendRateLimit(rl, "rate_limit", "", map[string]any{"kind": "codex_main", "complete": true})
	}
	if additional, ok := raw["additional_rate_limits"].([]any); ok {
		for i, entry := range additional {
			item, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			feature := mapText(item, "metered_feature", "meteredFeature", "limit_name", "limitName")
			normFeature := strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(strings.ToLower(feature))
			scope := map[string]any{"kind": "feature", "key": feature, "complete": false}
			keyPrefix := fmt.Sprintf("extra_%d", i+1)
			if normFeature == "spark" || normFeature == "codex_spark" || normFeature == "gpt_5_3_codex_spark" {
				scope = map[string]any{"kind": "codex_spark", "complete": true}
				keyPrefix = "spark"
			} else if normFeature != "" {
				keyPrefix = normFeature
			}
			if rl, ok := item["rate_limit"].(map[string]any); ok {
				appendRateLimit(rl, fmt.Sprintf("additional_rate_limits %d / rate_limit", i+1), keyPrefix, scope)
			}
		}
	}
	return out
}
