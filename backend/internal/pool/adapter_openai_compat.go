package pool

import (
	"strings"
	"time"
)

// OpenAICompatAdapter handles CPA's openai-compatibility custom AI providers.
type OpenAICompatAdapter struct{}

func NewOpenAICompatAdapter() *OpenAICompatAdapter { return &OpenAICompatAdapter{} }

func (a *OpenAICompatAdapter) Provider() string { return "openai-compatibility" }
func (a *OpenAICompatAdapter) Aliases() []string {
	return []string{"openai-compatible", "custom_provider"}
}

func (a *OpenAICompatAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		WindowQuota: false,
		FollowCycle: false,
		Inspection:  false,
	}
}

func (a *OpenAICompatAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize("openai-compatibility", a.Capabilities(), raw)
}

func (a *OpenAICompatAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	now := time.Now()
	name := mapText(raw, "name")
	disabled, _ := raw["disabled"].(bool)
	status := StatusActive
	if disabled {
		status = StatusDisabled
	}
	providerKey := OpenAICompatibleProviderKey(name)
	models := configuredModelAliases(raw)
	meta := map[string]any{
		"section":     section,
		"base_url":    mapText(raw, "base-url", "base_url"),
		"model_count": len(models),
		"models":      models,
	}
	return PoolResource{
		ResourceKey:     ResourceKeyForProvider("openai-compatibility", name),
		Kind:            KindProvider,
		Provider:        "openai-compatibility",
		DisplayName:     name,
		Status:          status,
		Priority:        int(mapInt64(raw["priority"])),
		RouteProvider:   providerKey,
		RouteCompatName: name,
		Capabilities:    a.Capabilities(),
		Metadata:        meta,
		LastSyncedAt:    now,
		UpdatedAt:       now,
	}
}

func (a *OpenAICompatAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	pName := strings.ToLower(strings.TrimSpace(res.RouteCompatName))
	if pName == "" {
		pName = strings.ToLower(strings.TrimSpace(res.DisplayName))
	}
	if pName == "" {
		return false
	}
	uProv := strings.ToLower(strings.TrimSpace(usage.Provider))
	pKey := strings.ToLower(strings.TrimSpace(res.RouteProvider))
	if pKey == "" {
		pKey = OpenAICompatibleProviderKey(pName)
	}
	if uProv == pName || uProv == pKey {
		return true
	}
	if strings.HasPrefix(uProv, "openai-compatible:") && strings.TrimPrefix(uProv, "openai-compatible:") == pName {
		return true
	}
	if strings.HasPrefix(uProv, "openai-compatibility:") && strings.TrimPrefix(uProv, "openai-compatibility:") == pName {
		return true
	}
	if uProv == "openai-compatibility" && strings.TrimSpace(usage.AuthName) != "" && strings.EqualFold(strings.TrimSpace(usage.AuthName), pName) {
		return true
	}
	return false
}

func (a *OpenAICompatAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	routeProv := res.RouteProvider
	if routeProv == "" {
		routeProv = OpenAICompatibleProviderKey(res.RouteCompatName)
	}
	return RouteTarget{
		PlanID:       planID,
		PlanName:     planName,
		ResourceKey:  res.ResourceKey,
		ResourceKind: KindProvider,
		Provider:     routeProv,
		CompatName:   res.RouteCompatName,
		RemainingUSD: remainingUSD,
	}
}

// APIKeyProviderAdapter handles static CPA API-key provider sections
// (gemini-api-key, claude-api-key, codex-api-key, vertex-api-key, xai-api-key, meta-api-key, interactions-api-key).
type APIKeyProviderAdapter struct{}

func NewAPIKeyProviderAdapter() *APIKeyProviderAdapter { return &APIKeyProviderAdapter{} }

func (a *APIKeyProviderAdapter) Provider() string { return "api-key-provider" }
func (a *APIKeyProviderAdapter) Aliases() []string {
	return []string{
		"gemini-api-key",
		"interactions-api-key",
		"codex-api-key",
		"xai-api-key",
		"meta-api-key",
		"claude-api-key",
		"vertex-api-key",
	}
}

func (a *APIKeyProviderAdapter) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{WindowQuota: false, FollowCycle: false, Inspection: false}
}

func (a *APIKeyProviderAdapter) NormalizeCredential(raw RawAuthFile) PoolResource {
	return baseCredentialNormalize(NormalizeProviderName(raw.Provider), a.Capabilities(), raw)
}

func sectionToRouteProvider(section string) string {
	s := strings.ToLower(strings.TrimSpace(section))
	s = strings.TrimSuffix(s, "-api-key")
	return NormalizeProviderName(s)
}

func (a *APIKeyProviderAdapter) NormalizeProvider(section string, raw map[string]any) PoolResource {
	now := time.Now()
	routeProv := sectionToRouteProvider(section)
	authIndex := mapText(raw, "auth-index", "auth_index")
	baseURL := mapText(raw, "base-url", "base_url")
	prefix := mapText(raw, "prefix")
	apiKey := mapText(raw, "api-key", "api_key")
	identity := authIndex
	if identity == "" {
		identity = apiKey + "\x00" + baseURL
	}
	displayName := prefix
	if displayName == "" {
		displayName = baseURL
	}
	if displayName == "" {
		displayName = section
	}
	if authIndex != "" && !strings.Contains(displayName, authIndex) {
		displayName = displayName + " (" + authIndex + ")"
	}
	disabled, _ := raw["disabled"].(bool)
	status := StatusActive
	if disabled {
		status = StatusDisabled
	}
	meta := map[string]any{
		"section":  section,
		"base_url": baseURL,
		"prefix":   prefix,
	}
	// Models configured on the entry (client-facing aliases); empty means the
	// provider serves CPA's built-in models for its channel.
	if models := configuredModelAliases(raw); len(models) > 0 {
		meta["models"] = models
	}
	return PoolResource{
		ResourceKey:    ResourceKeyForProvider(section, identity),
		Kind:           KindProvider,
		Provider:       routeProv,
		DisplayName:    displayName,
		Status:         status,
		Priority:       int(mapInt64(raw["priority"])),
		RouteProvider:  routeProv,
		RouteAuthIndex: authIndex,
		Capabilities:   a.Capabilities(),
		Metadata:       meta,
		LastSyncedAt:   now,
		UpdatedAt:      now,
	}
}

func (a *APIKeyProviderAdapter) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	uProv := NormalizeProviderName(usage.Provider)
	if uProv != NormalizeProviderName(res.RouteProvider) && uProv != NormalizeProviderName(res.Provider) {
		return false
	}
	if res.RouteAuthIndex != "" && strings.TrimSpace(usage.AuthIndex) != "" {
		return strings.EqualFold(res.RouteAuthIndex, strings.TrimSpace(usage.AuthIndex))
	}
	return res.RouteAuthIndex == ""
}

func (a *APIKeyProviderAdapter) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return RouteTarget{
		PlanID:       planID,
		PlanName:     planName,
		ResourceKey:  res.ResourceKey,
		ResourceKind: KindProvider,
		Provider:     res.RouteProvider,
		AuthIndex:    res.RouteAuthIndex,
		RemainingUSD: remainingUSD,
	}
}

// configuredModelAliases returns the client-facing names of a provider
// entry's "models" list (alias, falling back to name).
func configuredModelAliases(raw map[string]any) []string {
	models := []string{}
	rawModels, _ := raw["models"].([]any)
	for _, item := range rawModels {
		if mMap, ok := item.(map[string]any); ok {
			if alias := mapText(mMap, "alias", "name"); alias != "" {
				models = append(models, alias)
			}
		}
	}
	return models
}
