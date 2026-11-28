package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// KimiAdapter supports Kimi OAuth credentials with standardized quota window observation.
type KimiAdapter struct{}

func NewKimiAdapter() *KimiAdapter       { return &KimiAdapter{} }
func (a *KimiAdapter) Provider() string  { return "kimi" }
func (a *KimiAdapter) Aliases() []string { return nil }
func (a *KimiAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowDaily, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
	}
}
func (a *KimiAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize("kimi", a.Capabilities(), raw)
}
func (a *KimiAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}
func (a *KimiAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "kimi")
}
func (a *KimiAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return baseCredentialRouteTarget(res, planID, planName, remainingUSD)
}
func (a *KimiAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return nil, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       "https://api.kimi.com/coding/v1/usages",
		Headers:   map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json"},
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("kimi usage returned HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return nil, err
	}
	var out []ObservedWindow
	if limits, ok := raw["limits"].([]any); ok {
		for _, item := range limits {
			lm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			detail, _ := lm["detail"].(map[string]any)
			if detail == nil {
				detail = lm
			}
			limitVal, okL := mapFloat(detail["limit"])
			remVal, okR := mapFloat(detail["remaining"])
			if !okL || !okR || limitVal <= 0 {
				continue
			}
			remPct := RoundUSD((remVal/limitVal)*100, 4)
			if remPct < 0 {
				remPct = 0
			}
			if remPct > 100 {
				remPct = 100
			}
			winMap, _ := lm["window"].(map[string]any)
			durSec := mapInt64(winMap["duration"]) * 60
			wKey := ClassifyWindowKey(durSec, mapText(lm, "scope", "name"), "")
			if wKey == "" {
				wKey = WindowDaily
			}
			resetMS := parseTimeMS(detail["resetTime"])
			out = append(out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      wKey,
				RemainingPercent: remPct,
				UsedPercent:      RoundUSD(100-remPct, 4),
				PeriodSeconds:    durSec,
				CycleEndMS:       resetMS,
				ResetAtMS:        resetMS,
				Raw:              lm,
			})
		}
	}
	return out, nil
}

// XAIAdapter supports xAI / Grok credentials.
type XAIAdapter struct{}

func NewXAIAdapter() *XAIAdapter        { return &XAIAdapter{} }
func (a *XAIAdapter) Provider() string  { return "xai" }
func (a *XAIAdapter) Aliases() []string { return []string{"grok"} }
func (a *XAIAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{WindowQuota: false, FollowCycle: false, Inspection: false}
}
func (a *XAIAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize("xai", a.Capabilities(), raw)
}
func (a *XAIAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}
func (a *XAIAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "xai", "grok")
}
func (a *XAIAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return baseCredentialRouteTarget(res, planID, planName, remainingUSD)
}

// DevinAdapter supports Devin credentials.
type DevinAdapter struct{}

func NewDevinAdapter() *DevinAdapter      { return &DevinAdapter{} }
func (a *DevinAdapter) Provider() string  { return "devin" }
func (a *DevinAdapter) Aliases() []string { return nil }
func (a *DevinAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{WindowQuota: false, FollowCycle: false, Inspection: false}
}
func (a *DevinAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize("devin", a.Capabilities(), raw)
}
func (a *DevinAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}
func (a *DevinAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "devin")
}
func (a *DevinAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return baseCredentialRouteTarget(res, planID, planName, remainingUSD)
}

// MetaAdapter supports Meta credentials.
type MetaAdapter struct{}

func NewMetaAdapter() *MetaAdapter       { return &MetaAdapter{} }
func (a *MetaAdapter) Provider() string  { return "meta" }
func (a *MetaAdapter) Aliases() []string { return nil }
func (a *MetaAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{WindowQuota: false, FollowCycle: false, Inspection: false}
}
func (a *MetaAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize("meta", a.Capabilities(), raw)
}
func (a *MetaAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}
func (a *MetaAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "meta")
}
func (a *MetaAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return baseCredentialRouteTarget(res, planID, planName, remainingUSD)
}
