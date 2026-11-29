package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

const antigravityQuotaURL = "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"

type AntigravityAdapter struct{}

func NewAntigravityAdapter() *AntigravityAdapter { return &AntigravityAdapter{} }

func (a *AntigravityAdapter) Provider() string  { return "antigravity" }
func (a *AntigravityAdapter) Aliases() []string { return nil }

func (a *AntigravityAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota:      true,
		SupportedWindows: []string{Window5h, WindowDaily, WindowWeekly},
		FollowCycle:      true,
		Inspection:       true,
		ModelConfig:      true,
		Subscription:     false,
		ResetCredits:     false,
	}
}

func (a *AntigravityAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	res := baseCredentialNormalize("antigravity", a.Capabilities(), raw)
	res.RouteProvider = "antigravity"
	return res
}

func (a *AntigravityAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}

func (a *AntigravityAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	return baseCredentialMatchUsage(res, usage, "antigravity")
}

func (a *AntigravityAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	t := baseCredentialRouteTarget(res, planID, planName, remainingUSD)
	t.Provider = "antigravity"
	return t
}

func (a *AntigravityAdapter) resolveProjectID(ctx context.Context, gw CPAGateway, res PoolResource) string {
	if res.Metadata != nil {
		if project := mapText(res.Metadata, "project_id", "project"); project != "" {
			return project
		}
	}
	if gw != nil && strings.TrimSpace(res.RouteCredentialName) != "" {
		if fileBody, err := gw.DownloadAuthFile(ctx, res.RouteCredentialName); err == nil && len(fileBody) > 0 {
			var detail map[string]any
			if json.Unmarshal(fileBody, &detail) == nil && detail != nil {
				return mapText(detail, "project_id", "project")
			}
		}
	}
	return ""
}

func (a *AntigravityAdapter) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	project := a.resolveProjectID(ctx, gw, res)
	if project == "" {
		return QuotaObservation{}, errors.New("此凭证缺少 project_id，无法查询额度")
	}
	bodyBytes, _ := json.Marshal(map[string]string{"project": project})
	resp, err := gw.ProxyAPICall(ctx, ProxyAPICallRequest{
		AuthIndex: res.RouteAuthIndex,
		Method:    http.MethodPost,
		URL:       antigravityQuotaURL,
		Headers: map[string]string{
			"Authorization": "Bearer $TOKEN$",
			"Content-Type":  "application/json",
		},
		Data: string(bodyBytes),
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
	if buckets, ok := raw["buckets"].([]any); ok {
		for _, b := range buckets {
			bm, ok := b.(map[string]any)
			if !ok {
				continue
			}
			frac, okFrac := mapFloat(bm["remainingFraction"])
			if !okFrac {
				frac, okFrac = mapFloat(bm["remaining_fraction"])
			}
			if !okFrac {
				continue
			}
			rem := clampPercent(RoundUSD(frac*100, 4))
			modelID := mapText(bm, "modelId", "model_id", "modelGroup", "name")
			if modelID == "" {
				continue
			}
			wKey := "bucket:" + strings.ToLower(strings.ReplaceAll(modelID, " ", "_"))
			resetMS := parseTimeMS(firstPresent(bm, "resetTime", "reset_time"))
			period := genericQuotaDuration(bm, modelID)
			if period <= 0 {
				period = FiveHourPeriodSeconds
			}
			cycleStart := int64(0)
			if resetMS > 0 && period > 0 {
				cycleStart = resetMS - period*1000
			}
			out = append(out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      modelID,
				ProviderWindowID: "models / " + modelID,
				ModelScope:       map[string]any{"kind": "models", "models": []any{modelID}, "complete": true},
				RemainingPercent: rem,
				UsedPercent:      RoundUSD(100-rem, 4),
				PeriodSeconds:    period,
				CycleStartMS:     cycleStart,
				CycleEndMS:       resetMS,
				ResetAtMS:        resetMS,
				Raw:              bm,
			})
		}
	}
	if len(out) == 0 {
		if modelsMap, ok := raw["models"].(map[string]any); ok {
			modelIDs := make([]string, 0, len(modelsMap))
			for id := range modelsMap {
				modelIDs = append(modelIDs, id)
			}
			sort.Strings(modelIDs)
			for _, modelID := range modelIDs {
				entry, ok := modelsMap[modelID].(map[string]any)
				if !ok {
					continue
				}
				qi, _ := entry["quotaInfo"].(map[string]any)
				if qi == nil {
					qi, _ = entry["quota_info"].(map[string]any)
				}
				if qi == nil {
					qi = entry
				}
				frac, okFrac := mapFloat(qi["remainingFraction"])
				if !okFrac {
					frac, okFrac = mapFloat(qi["remaining_fraction"])
				}
				if !okFrac {
					continue
				}
				rem := clampPercent(RoundUSD(frac*100, 4))
				resetMS := parseTimeMS(firstPresent(qi, "resetTime", "reset_time"))
				period := genericQuotaDuration(qi, modelID)
				if period <= 0 {
					period = FiveHourPeriodSeconds
				}
				cycleStart := int64(0)
				if resetMS > 0 && period > 0 {
					cycleStart = resetMS - period*1000
				}
				out = append(out, ObservedWindow{
					WindowKey:        "bucket:" + strings.ToLower(strings.ReplaceAll(modelID, " ", "_")),
					WindowLabel:      modelID,
					ProviderWindowID: "models / " + modelID + " / quotaInfo",
					ModelScope:       map[string]any{"kind": "models", "models": []any{modelID}, "complete": true},
					RemainingPercent: rem,
					UsedPercent:      RoundUSD(100-rem, 4),
					PeriodSeconds:    period,
					CycleStartMS:     cycleStart,
					CycleEndMS:       resetMS,
					ResetAtMS:        resetMS,
					Raw:              qi,
				})
			}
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

func (a *AntigravityAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := a.ObserveQuota(ctx, gw, res)
	if err != nil {
		return nil, err
	}
	return obs.Windows, nil
}
