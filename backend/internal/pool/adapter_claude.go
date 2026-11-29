package pool

import (
	"context"
	"encoding/json"
	"errors"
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

func (a *ClaudeAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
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
		return QuotaObservation{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QuotaObservation{}, fmt.Errorf("额度查询失败（HTTP %d）", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return QuotaObservation{}, errors.New("额度响应不是 JSON")
	}
	var out []ObservedWindow
	for _, spec := range []struct {
		field     string
		wKey      string
		label     string
		periodSec int64
		scope     map[string]any
	}{
		{"five_hour", Window5h, "five_hour", FiveHourPeriodSeconds, map[string]any{"kind": "all", "complete": true}},
		{"seven_day", WindowWeekly, "seven_day", WeeklyPeriodSeconds, map[string]any{"kind": "all", "complete": true}},
		{"seven_day_sonnet", "weekly:sonnet", "seven_day_sonnet", WeeklyPeriodSeconds, map[string]any{"kind": "family", "key": "sonnet", "complete": true}},
		{"seven_day_opus", "weekly:opus", "seven_day_opus", WeeklyPeriodSeconds, map[string]any{"kind": "family", "key": "opus", "complete": true}},
		{"seven_day_oauth_apps", "weekly:oauth_apps", "seven_day_oauth_apps", WeeklyPeriodSeconds, map[string]any{"kind": "feature", "key": "seven_day_oauth_apps", "complete": false}},
		{"seven_day_cowork", "weekly:cowork", "seven_day_cowork", WeeklyPeriodSeconds, map[string]any{"kind": "feature", "key": "seven_day_cowork", "complete": false}},
	} {
		win, ok := raw[spec.field].(map[string]any)
		if !ok || win == nil {
			continue
		}
		util, okUtil := mapFloat(win["utilization"])
		if !okUtil {
			continue
		}
		util = clampPercent(util)
		resetMS := parseTimeMS(win["resets_at"])
		cycleStart := int64(0)
		if resetMS > 0 {
			cycleStart = resetMS - spec.periodSec*1000
		}
		out = append(out, ObservedWindow{
			WindowKey:        spec.wKey,
			WindowLabel:      spec.label,
			ProviderWindowID: spec.field,
			ModelScope:       cloneScopeMap(spec.scope),
			RemainingPercent: RoundUSD(100-util, 4),
			UsedPercent:      RoundUSD(util, 4),
			PeriodSeconds:    spec.periodSec,
			CycleStartMS:     cycleStart,
			CycleEndMS:       resetMS,
			ResetAtMS:        resetMS,
			Raw:              win,
		})
	}
	return QuotaObservation{
		Windows: out,
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}

func (a *ClaudeAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}
