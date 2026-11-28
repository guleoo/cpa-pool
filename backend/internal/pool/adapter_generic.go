package pool

import "strings"

// GenericAdapter is the fallback strategy for any CPA credential or provider
// that does not have a dedicated adapter yet.
type GenericAdapter struct{}

func NewGenericAdapter() *GenericAdapter { return &GenericAdapter{} }

func (a *GenericAdapter) Provider() string  { return "generic" }
func (a *GenericAdapter) Aliases() []string { return nil }

func (a *GenericAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota: false,
		FollowCycle: false,
		Inspection:  false,
	}
}

func (a *GenericAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize(NormalizeProviderName(raw.Provider), a.Capabilities(), raw)
}

func (a *GenericAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	return NewAPIKeyProviderAdapter().NormalizeProvider(section, raw)
}

func (a *GenericAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	if res.Kind == KindProvider {
		return NewAPIKeyProviderAdapter().MatchUsage(res, usage)
	}
	return baseCredentialMatchUsage(res, usage, strings.ToLower(res.Provider), strings.ToLower(res.RouteProvider))
}

func (a *GenericAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	if res.Kind == KindProvider {
		return NewAPIKeyProviderAdapter().BuildRouteTarget(res, planID, planName, remainingUSD)
	}
	return baseCredentialRouteTarget(res, planID, planName, remainingUSD)
}
