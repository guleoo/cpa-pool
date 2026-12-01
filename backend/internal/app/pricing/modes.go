package pricing

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

// UltrafastGPT62CutoffUTC is March 1, 2027 00:00 Pacific (08:00 UTC before DST),
// matching sub2api's official GPT-6.2 Sol/Astra Ultra Fast 3x -> 6x boundary.
var UltrafastGPT62CutoffUTC = time.Date(2027, time.March, 1, 8, 0, 0, 0, time.UTC)

// UltrafastGPT62CutoffUnix is the Unix timestamp for UltrafastGPT62CutoffUTC (1803888000).
const UltrafastGPT62CutoffUnix int64 = 1803888000

var modelDateSuffixRE = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

func ValidatePricingModes(p ModelPricePayload) error {
	if p.LongContextThresholdTokens != nil && *p.LongContextThresholdTokens < 1 {
		return core.ValidationError("长上下文阈值必须大于 0")
	}
	for _, v := range []*float64{p.LongContextInputUSDPerMillion, p.LongContextOutputUSDPerMillion, p.LongContextCacheReadUSDPerMillion, p.LongContextCacheCreationUSDPerMillion, p.FastInputUSDPerMillion, p.FastOutputUSDPerMillion, p.FastCacheReadUSDPerMillion, p.FastCacheCreationUSDPerMillion} {
		if v != nil && !finiteNonNegative(*v) {
			return core.ValidationError("价格必须为有限的非负数")
		}
	}
	if p.UltrafastMultiplier != nil {
		v := *p.UltrafastMultiplier
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return core.ValidationError("Ultra Fast 倍率必须为大于 0 的有限数字")
		}
	}
	return nil
}

// IsUltrafastServiceTier reports whether a service tier selects Ultra Fast billing.
func IsUltrafastServiceTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "ultrafast", "ultra_fast", "ultra-fast":
		return true
	default:
		return false
	}
}

// NormalizeOpenAIModelBase strips provider prefix, reasoning effort suffixes,
// and trailing YYYY-MM-DD version dates to identify the canonical model family.
func NormalizeOpenAIModelBase(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(m, "/"); idx >= 0 && idx < len(m)-1 {
		m = strings.TrimSpace(m[idx+1:])
	}
	for _, suffix := range []string{"-none", "-minimal", "-low", "-medium", "-high", "-xhigh", "-max"} {
		if strings.HasSuffix(m, suffix) {
			m = strings.TrimSuffix(m, suffix)
			break
		}
	}
	m = modelDateSuffixRE.ReplaceAllString(m, "")
	return m
}

// DefaultOpenAIUltrafastMultiplier returns the model-owned Ultra Fast multiplier
// at the given request instant, aligned with sub2api:
//   - gpt-6.2-sol / gpt-6.2-astra: 3x before 2027-03-01 00:00 PT, 6x from then on
//   - gpt-6-astra (incl. gpt-6 alias) / gpt-6.1-sol: 6x
//   - other models: 2x
func DefaultOpenAIUltrafastMultiplier(model string, at time.Time) float64 {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	base := NormalizeOpenAIModelBase(model)
	switch {
	case base == "gpt-6.2-sol" || strings.HasPrefix(base, "gpt-6.2-sol-") ||
		base == "gpt-6.2-astra" || strings.HasPrefix(base, "gpt-6.2-astra-"):
		if at.Before(UltrafastGPT62CutoffUTC) {
			return 3.0
		}
		return 6.0
	case base == "gpt-6" || base == "gpt-6-astra" || strings.HasPrefix(base, "gpt-6-astra-") ||
		base == "gpt-6.1-sol" || strings.HasPrefix(base, "gpt-6.1-sol-"):
		return 6.0
	default:
		return 2.0
	}
}

// EffectiveUltrafastMultiplier resolves the active Ultra Fast multiplier with
// priority: explicit model_prices.ultrafast_multiplier > model built-in > 2x.
func EffectiveUltrafastMultiplier(base ModelPrice, model string, at time.Time) float64 {
	if base.UltrafastMultiplier != nil && *base.UltrafastMultiplier > 0 && !math.IsNaN(*base.UltrafastMultiplier) && !math.IsInf(*base.UltrafastMultiplier, 0) {
		return *base.UltrafastMultiplier
	}
	if strings.TrimSpace(model) == "" {
		model = base.Model
	}
	return DefaultOpenAIUltrafastMultiplier(model, at)
}

// EffectiveModelPrice applies the effective pricing mode to the complete request.
// Strict context thresholds take precedence over Fast; Ultra Fast applies its
// configured or model-owned multiplier independently of Fast (combining with
// long-context rates if the model also defines a strict context threshold).
func EffectiveModelPrice(base ModelPrice, r core.UsageRecord) (ModelPrice, string) {
	tier := r.ServiceTier
	if tier == nil {
		tier = UsageServiceTier(r.RawJSON, r.Provider, r.Auth)
	}
	isLong := base.LongContextThresholdTokens != nil && UsageAggregateInputTokens(r) > *base.LongContextThresholdTokens
	isUltrafast := tier != nil && IsUltrafastServiceTier(*tier)

	applyRates := func(rates []*float64) {
		fields := []*float64{&base.InputUSDPerMillion, &base.OutputUSDPerMillion, &base.CacheReadUSDPerMillion, &base.CacheCreationUSDPerMillion}
		for i, v := range rates {
			if v != nil {
				*fields[i] = *v
			}
		}
	}

	if isLong {
		applyRates([]*float64{base.LongContextInputUSDPerMillion, base.LongContextOutputUSDPerMillion, base.LongContextCacheReadUSDPerMillion, base.LongContextCacheCreationUSDPerMillion})
	}
	if isUltrafast {
		modelName := base.Model
		if r.Model != nil && strings.TrimSpace(*r.Model) != "" {
			modelName = *r.Model
		}
		mult := EffectiveUltrafastMultiplier(base, modelName, r.Timestamp)
		base.InputUSDPerMillion *= mult
		base.OutputUSDPerMillion *= mult
		base.CacheReadUSDPerMillion *= mult
		base.CacheCreationUSDPerMillion *= mult
		return base, "ultrafast"
	}
	if isLong {
		return base, "long_context"
	}
	if base.FastEnabled && tier != nil && (strings.EqualFold(strings.TrimSpace(*tier), "fast") || strings.EqualFold(strings.TrimSpace(*tier), "priority")) {
		applyRates([]*float64{base.FastInputUSDPerMillion, base.FastOutputUSDPerMillion, base.FastCacheReadUSDPerMillion, base.FastCacheCreationUSDPerMillion})
		return base, "fast"
	}
	return base, "standard"
}

func RecordPricingMode(r core.UsageRecord, prices map[[2]string]ModelPrice) string {
	p := FindMatchingPrice(prices, r.Provider, r.Model)
	if p == nil {
		return "standard"
	}
	_, mode := EffectiveModelPrice(*p, r)
	return mode
}

// UsageServiceTier extracts the effective service tier from request/response telemetry in raw_json.
func UsageServiceTier(raw string, provider, _ *string) *string {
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
	identity := strings.ToLower(core.ValueOr(provider, "") + " " + read("provider") + " " + read("executor_type", "executorType") + " " + read("auth_provider_snapshot", "authProviderSnapshot") + " " + read("auth_type", "authType"))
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

// UsagePricingProjectionSQL keeps summary and credential scans on the same tier
// semantics without loading potentially large raw telemetry into memory.
func UsagePricingProjectionSQL() string {
	fields := []string{"provider", "executor_type", "executorType", "auth_provider_snapshot", "authProviderSnapshot", "auth_type", "authType", "request_service_tier", "requestServiceTier", "response_service_tier", "responseServiceTier", "service_tier", "serviceTier"}
	parts := make([]string, 0, len(fields)*2)
	for _, field := range fields {
		parts = append(parts, "'"+field+"'", "json_extract(raw_json, '$."+field+"')")
	}
	return "CASE WHEN json_valid(raw_json) THEN json_object(" + strings.Join(parts, ",") + ") ELSE '{}' END"
}
