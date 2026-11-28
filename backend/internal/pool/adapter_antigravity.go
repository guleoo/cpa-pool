package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
		Inspection:       false,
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

func (a *AntigravityAdapter) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	if gw == nil || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return nil, nil
	}
	project := ""
	if res.Metadata != nil {
		project = mapText(res.Metadata, "project_id", "project")
	}
	if project == "" {
		return nil, fmt.Errorf("antigravity resource missing project_id")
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
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("antigravity quota returned HTTP %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return nil, err
	}
	buckets, _ := raw["buckets"].([]any)
	var out []ObservedWindow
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
		rem := RoundUSD(frac*100, 4)
		if rem < 0 {
			rem = 0
		}
		if rem > 100 {
			rem = 100
		}
		modelID := mapText(bm, "modelId", "model_id", "modelGroup", "name")
		if modelID == "" {
			continue
		}
		wKey := "bucket:" + strings.ToLower(strings.ReplaceAll(modelID, " ", "_"))
		resetMS := parseTimeMS(bm["resetTime"])
		if resetMS == 0 {
			resetMS = parseTimeMS(bm["reset_time"])
		}
		out = append(out, ObservedWindow{
			WindowKey:        wKey,
			WindowLabel:      modelID,
			RemainingPercent: rem,
			UsedPercent:      RoundUSD(100-rem, 4),
			PeriodSeconds:    FiveHourPeriodSeconds,
			CycleEndMS:       resetMS,
			ResetAtMS:        resetMS,
			Raw:              bm,
		})
	}
	return out, nil
}
