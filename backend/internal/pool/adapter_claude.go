package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

type ClaudeAdapter struct{}

func NewClaudeAdapter() *ClaudeAdapter { return &ClaudeAdapter{} }

func (a *ClaudeAdapter) Provider() string  { return "claude" }
func (a *ClaudeAdapter) Aliases() []string { return []string{"anthropic"} }

func (a *ClaudeAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
		ModelConfig:      true,
		Subscription:     false,
		ResetCredits:     false,
	}
}

func (a *ClaudeAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	res := baseCredentialNormalize("claude", a.Capabilities(), raw)
	res.RouteProvider = "claude"
	return res
}

func (a *ClaudeAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}

func (a *ClaudeAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "claude", "anthropic")
}

func (a *ClaudeAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	t := baseCredentialRouteTarget(res, planID, planName, remainingUSD)
	t.Provider = "claude"
	return t
}

func (a *ClaudeAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return nil, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       claudeUsageURL,
		Headers: map[string]string{
			"Authorization":  "Bearer $TOKEN$",
			"Content-Type":   "application/json",
			"anthropic-beta": "oauth-2025-04-20",
		},
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("claude usage returned HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return nil, err
	}
	var out []ObservedWindow
	for _, spec := range []struct {
		field     string
		wKey      string
		label     string
		periodSec int64
	}{
		{"five_hour", Window5h, "5h", FiveHourPeriodSeconds},
		{"seven_day", WindowWeekly, "weekly", WeeklyPeriodSeconds},
	} {
		win, ok := raw[spec.field].(map[string]any)
		if !ok || win == nil {
			continue
		}
		util, okUtil := mapFloat(win["utilization"])
		if !okUtil {
			continue
		}
		if util < 0 {
			util = 0
		}
		if util > 100 {
			util = 100
		}
		resetMS := parseTimeMS(win["resets_at"])
		cycleStart := int64(0)
		if resetMS > 0 {
			cycleStart = resetMS - spec.periodSec*1000
		}
		out = append(out, ObservedWindow{
			WindowKey:        spec.wKey,
			WindowLabel:      spec.label,
			RemainingPercent: RoundUSD(100-util, 4),
			UsedPercent:      RoundUSD(util, 4),
			PeriodSeconds:    spec.periodSec,
			CycleStartMS:     cycleStart,
			CycleEndMS:       resetMS,
			ResetAtMS:        resetMS,
			Raw:              win,
		})
	}
	return out, nil
}
