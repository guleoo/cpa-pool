package app

import (
	"encoding/json"
	"strings"
)

func validatePricingModes(p modelPricePayload) error {
	if p.LongContextThresholdTokens != nil && *p.LongContextThresholdTokens < 1 {
		return validationError("长上下文阈值必须大于 0")
	}
	for _, v := range []*float64{p.LongContextInputUSDPerMillion, p.LongContextOutputUSDPerMillion, p.LongContextCacheReadUSDPerMillion, p.LongContextCacheCreationUSDPerMillion, p.FastInputUSDPerMillion, p.FastOutputUSDPerMillion, p.FastCacheReadUSDPerMillion, p.FastCacheCreationUSDPerMillion} {
		if v != nil && !finiteNonNegative(*v) {
			return validationError("价格必须为有限的非负数")
		}
	}
	return nil
}

// One rate set applies to the complete request. Strict context thresholds take
// precedence over Fast; neither rule changes previously frozen costs.
func effectiveModelPrice(base ModelPrice, r UsageRecord) (ModelPrice, string) {
	mode := "standard"
	var rates []*float64
	if base.LongContextThresholdTokens != nil && usageAggregateInputTokens(r) > *base.LongContextThresholdTokens {
		mode = "long_context"
		rates = []*float64{base.LongContextInputUSDPerMillion, base.LongContextOutputUSDPerMillion, base.LongContextCacheReadUSDPerMillion, base.LongContextCacheCreationUSDPerMillion}
	} else if base.FastEnabled {
		tier := r.ServiceTier
		if tier == nil {
			tier = usageServiceTier(r.RawJSON, r.Provider, r.Auth)
		}
		if tier != nil && (strings.EqualFold(strings.TrimSpace(*tier), "fast") || strings.EqualFold(strings.TrimSpace(*tier), "priority")) {
			mode = "fast"
			rates = []*float64{base.FastInputUSDPerMillion, base.FastOutputUSDPerMillion, base.FastCacheReadUSDPerMillion, base.FastCacheCreationUSDPerMillion}
		}
	}
	if rates != nil {
		fields := []*float64{&base.InputUSDPerMillion, &base.OutputUSDPerMillion, &base.CacheReadUSDPerMillion, &base.CacheCreationUSDPerMillion}
		for i, v := range rates {
			if v != nil {
				*fields[i] = *v
			}
		}
	}
	return base, mode
}

func recordPricingMode(r UsageRecord, prices map[[2]string]ModelPrice) string {
	p := findMatchingPrice(prices, r.Provider, r.Model)
	if p == nil {
		return "standard"
	}
	_, mode := effectiveModelPrice(*p, r)
	return mode
}

// Preserve request/response telemetry in raw_json. Codex prefers the requested
func usageServiceTier(raw string, provider, _ *string) *string {
	var data map[string]any
	if json.Unmarshal([]byte(raw), &data) != nil {
		return nil
	}
	read := func(names ...string) string {
		for _, name := range names {
			if v, ok := data[name].(string); ok && strings.TrimSpace(v) != "" {
				return strings.ToLower(strings.TrimSpace(v))
			}
		}
		return ""
	}
	request := read("request_service_tier", "requestServiceTier")
	response := read("response_service_tier", "responseServiceTier")
	service := read("service_tier", "serviceTier")
	identity := strings.ToLower(valueOr(provider, "") + " " + read("provider") + " " + read("executor_type", "executorType") + " " + read("auth_provider_snapshot", "authProviderSnapshot") + " " + read("auth_type", "authType"))
	order := []string{response, service, request}
	if strings.Contains(identity, "codex") {
		order = []string{request, service, response}
	}
	for _, tier := range order {
		if tier != "" {
			return &tier
		}
	}
	return nil
}

// A small JSON projection keeps summary and credential scans on the same tier
// semantics without loading potentially large raw telemetry into memory.
func usagePricingProjectionSQL() string {
	fields := []string{"provider", "executor_type", "executorType", "auth_provider_snapshot", "authProviderSnapshot", "auth_type", "authType", "request_service_tier", "requestServiceTier", "response_service_tier", "responseServiceTier", "service_tier", "serviceTier"}
	parts := make([]string, 0, len(fields)*2)
	for _, field := range fields {
		parts = append(parts, "'"+field+"'", "json_extract(raw_json, '$."+field+"')")
	}
	return "CASE WHEN json_valid(raw_json) THEN json_object(" + strings.Join(parts, ",") + ") ELSE '{}' END"
}
