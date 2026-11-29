package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	kimiUsageURL  = "https://api.kimi.com/coding/v1/usages"
	xaiQuotaURL   = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	devinQuotaURL = "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus"
	devinBody     = `{"metadata":{"ideName":"chisel","ideVersion":"3000.10.21","apiKey":"$TOKEN$","locale":"en","os":"darwin","extensionVersion":"3000.10.21","clientName":"chisel"}}`
	metaQuotaURL  = "https://api.meta.ai/muse-code/key"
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
func (a *KimiAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       kimiUsageURL,
		Headers:   map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json"},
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
	if limits, ok := raw["limits"].([]any); ok {
		for i, item := range limits {
			lm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			detail, _ := lm["detail"].(map[string]any)
			if detail == nil {
				detail = lm
			}
			limitVal, okL := mapFloat(detail["limit"])
			if !okL || limitVal <= 0 {
				continue
			}
			var remPct float64
			if remVal, okR := mapFloat(detail["remaining"]); okR {
				remPct = clampPercent(RoundUSD((remVal/limitVal)*100, 4))
			} else if usedVal, okU := mapFloat(detail["used"]); okU {
				remPct = clampPercent(RoundUSD((1-usedVal/limitVal)*100, 4))
			} else {
				continue
			}
			winMap, _ := lm["window"].(map[string]any)
			durSec := genericQuotaDuration(winMap, "")
			if durSec <= 0 && winMap != nil {
				if d, ok := mapFloat(winMap["duration"]); ok && d > 0 {
					durSec = int64(d) * 60
				}
			}
			wKey := ClassifyWindowKey(durSec, mapText(lm, "scope", "name"), "")
			if wKey == "" {
				wKey = WindowDaily
			}
			resetMS := parseTimeMS(firstPresent(detail, "resetTime", "reset_time", "reset_at", "resets_at"))
			if resetMS == 0 && winMap != nil {
				resetMS = parseTimeMS(firstPresent(winMap, "resetTime", "reset_time", "reset_at", "resets_at"))
			}
			cycleStart := int64(0)
			if resetMS > 0 && durSec > 0 {
				cycleStart = resetMS - durSec*1000
			}
			out = append(out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      wKey,
				ProviderWindowID: fmt.Sprintf("limits %d / detail", i+1),
				ModelScope:       map[string]any{"kind": "all", "complete": true},
				RemainingPercent: remPct,
				UsedPercent:      RoundUSD(100-remPct, 4),
				PeriodSeconds:    durSec,
				CycleStartMS:     cycleStart,
				CycleEndMS:       resetMS,
				ResetAtMS:        resetMS,
				Raw:              lm,
			})
		}
	}
	if len(out) == 0 {
		out = parseGenericQuotaWindows(resp.Body)
	}
	return QuotaObservation{
		Windows: out,
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}
func (a *KimiAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}

// XAIAdapter supports xAI / Grok credentials.
type XAIAdapter struct{}

func NewXAIAdapter() *XAIAdapter        { return &XAIAdapter{} }
func (a *XAIAdapter) Provider() string  { return "xai" }
func (a *XAIAdapter) Aliases() []string { return []string{"grok"} }
func (a *XAIAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowDaily, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
	}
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
func (a *XAIAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodGet,
		URL:       xaiQuotaURL,
		Headers:   map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json"},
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
		Windows: parseGenericQuotaWindows(resp.Body),
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}
func (a *XAIAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}

// DevinAdapter supports Devin credentials.
type DevinAdapter struct{}

func NewDevinAdapter() *DevinAdapter      { return &DevinAdapter{} }
func (a *DevinAdapter) Provider() string  { return "devin" }
func (a *DevinAdapter) Aliases() []string { return nil }
func (a *DevinAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{WindowDaily, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
	}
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
func (a *DevinAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodPost,
		URL:       devinQuotaURL,
		Headers: map[string]string{
			"Content-Type":             "application/json",
			"Connect-Protocol-Version": "1",
		},
		Data: devinBody,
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
		Windows: parseGenericQuotaWindows(resp.Body),
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}
func (a *DevinAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}

// MetaAdapter supports Meta credentials.
type MetaAdapter struct{}

func NewMetaAdapter() *MetaAdapter       { return &MetaAdapter{} }
func (a *MetaAdapter) Provider() string  { return "meta" }
func (a *MetaAdapter) Aliases() []string { return nil }
func (a *MetaAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowDaily, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
	}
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
func (a *MetaAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	if strings.TrimSpace(res.RouteCredentialName) == "" {
		return QuotaObservation{}, errors.New("此凭证缺少文件名，无法读取 dca_token")
	}
	rawAuth, err := gw.DownloadAuthFile(ctx, res.RouteCredentialName)
	if err != nil {
		return QuotaObservation{}, err
	}
	var auth map[string]any
	if err := json.Unmarshal(rawAuth, &auth); err != nil {
		return QuotaObservation{}, errors.New("认证文件格式无效")
	}
	token := mapText(auth, "dca_token")
	if token == "" {
		return QuotaObservation{}, errors.New("此凭证缺少 dca_token")
	}
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodPost,
		URL:       metaQuotaURL,
		Headers: map[string]string{
			"Authorization": "Bearer " + token,
			"Content-Type":  "application/json",
			"x-api-version": "1.0.0",
		},
		Data: "{}",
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
		Windows: parseGenericQuotaWindows(resp.Body),
		RawBody: resp.Body,
		Source:  "adapter",
	}, nil
}
func (a *MetaAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}
