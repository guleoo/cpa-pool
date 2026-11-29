package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ProviderAdapter defines the minimal vendor-specific strategy contract.
// Implementations are pure, stateless, and registered per provider in AdapterRegistry.
type ProviderAdapter interface {
	Provider() string
	Aliases() []string
	Capabilities() ProviderCapabilities

	NormalizeCredential(raw RawAuthFile) PoolResource
	NormalizeProvider(section string, raw map[string]any) PoolResource
	MatchUsage(res PoolResource, usage UsageIdentity) bool
	BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget
}

// WindowObserver is an optional extension implemented by providers that expose
// standardized quota window observations (remaining %, period, reset_at).
type WindowObserver interface {
	ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error)
}

// QuotaObserver is the preferred extension implemented by providers that return
// both standardized quota windows and the raw upstream JSON payload in a single call.
type QuotaObserver interface {
	ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error)
}

// QuotaResetter is an optional extension implemented by providers that support
// consuming upstream quota reset credits (e.g. Codex rate-limit-reset-credits).
type QuotaResetter interface {
	ResetQuota(ctx context.Context, gw CPAGateway, res PoolResource, opts map[string]any) (QuotaResetResult, error)
}

// AdapterRegistry dispatches resource normalization, usage attribution, routing target
// generation, window observation, and quota reset to the registered provider adapter.
type AdapterRegistry struct {
	byName  map[string]ProviderAdapter
	generic ProviderAdapter
}

func NewAdapterRegistry(generic ProviderAdapter) *AdapterRegistry {
	if generic == nil {
		generic = NewGenericAdapter()
	}
	return &AdapterRegistry{
		byName:  map[string]ProviderAdapter{},
		generic: generic,
	}
}

func NewDefaultRegistry() *AdapterRegistry {
	reg := NewAdapterRegistry(NewGenericAdapter())
	reg.Register(NewCodexAdapter())
	reg.Register(NewClaudeAdapter())
	reg.Register(NewAntigravityAdapter())
	reg.Register(NewKimiAdapter())
	reg.Register(NewXAIAdapter())
	reg.Register(NewDevinAdapter())
	reg.Register(NewMetaAdapter())
	reg.Register(NewOpenAICompatAdapter())
	reg.Register(NewAPIKeyProviderAdapter())
	return reg
}

func (r *AdapterRegistry) Register(adapter ProviderAdapter) {
	if r == nil || adapter == nil {
		return
	}
	if name := strings.ToLower(strings.TrimSpace(adapter.Provider())); name != "" {
		r.byName[name] = adapter
	}
	for _, alias := range adapter.Aliases() {
		if a := strings.ToLower(strings.TrimSpace(alias)); a != "" {
			r.byName[a] = adapter
		}
	}
}

func (r *AdapterRegistry) For(provider string) ProviderAdapter {
	if r == nil {
		return NewGenericAdapter()
	}
	key := strings.ToLower(strings.TrimSpace(provider))
	if a, ok := r.byName[key]; ok {
		return a
	}
	norm := NormalizeProviderName(key)
	if a, ok := r.byName[norm]; ok {
		return a
	}
	if strings.HasPrefix(key, "openai-compatible-") || strings.HasPrefix(key, "openai-compatibility") {
		if a, ok := r.byName["openai-compatibility"]; ok {
			return a
		}
	}
	return r.generic
}

func (r *AdapterRegistry) NormalizeCredential(raw RawAuthFile) PoolResource {
	adapter := r.For(raw.Provider)
	return adapter.NormalizeCredential(raw)
}

func (r *AdapterRegistry) NormalizeProvider(section string, raw map[string]any) PoolResource {
	adapter := r.For(section)
	return adapter.NormalizeProvider(section, raw)
}

func (r *AdapterRegistry) MatchUsage(res PoolResource, usage UsageIdentity) bool {
	if res.Kind == KindProvider && strings.TrimSpace(res.RouteCompatName) == "" && !strings.EqualFold(strings.TrimSpace(res.Provider), "openai-compatibility") {
		return NewAPIKeyProviderAdapter().MatchUsage(res, usage)
	}
	return r.For(res.Provider).MatchUsage(res, usage)
}

func (r *AdapterRegistry) BuildRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	if res.Kind == KindProvider && strings.TrimSpace(res.RouteCompatName) == "" && !strings.EqualFold(strings.TrimSpace(res.Provider), "openai-compatibility") {
		return NewAPIKeyProviderAdapter().BuildRouteTarget(res, planID, planName, remainingUSD)
	}
	return r.For(res.Provider).BuildRouteTarget(res, planID, planName, remainingUSD)
}

// ObserveQuota is the single unified entry point for reading quota windows across
// all credential providers. It tries CPA's native plugin quota endpoint first when
// available, then falls back to the provider adapter's QuotaObserver/WindowObserver.
func (r *AdapterRegistry) ObserveQuota(ctx context.Context, gw CPAGateway, res PoolResource) (QuotaObservation, error) {
	if res.Kind != KindCredential || strings.TrimSpace(res.RouteAuthIndex) == "" {
		return QuotaObservation{}, nil
	}
	if gw != nil {
		if body, handled, err := gw.FetchPluginQuota(ctx, res.RouteAuthIndex, res.RouteProvider); handled {
			if err != nil {
				return QuotaObservation{}, err
			}
			if windows := parseCPAPluginQuotaWindows(body); len(windows) > 0 {
				return QuotaObservation{Windows: windows, RawBody: body, Source: "plugin"}, nil
			}
		}
	}
	adapter := r.For(res.Provider)
	if obs, ok := adapter.(QuotaObserver); ok {
		out, err := obs.ObserveQuota(ctx, gw, res)
		if err != nil {
			return QuotaObservation{}, err
		}
		if out.Source == "" {
			out.Source = "adapter"
		}
		return out, nil
	}
	if obs, ok := adapter.(WindowObserver); ok {
		windows, err := obs.ObserveWindows(ctx, gw, res)
		if err != nil {
			return QuotaObservation{}, err
		}
		return QuotaObservation{Windows: windows, Source: "adapter"}, nil
	}
	return QuotaObservation{}, ErrQuotaUnsupported
}

// ObserveWindows tries CPA's native plugin quota endpoint first when available,
// then falls back to the provider adapter's QuotaObserver/WindowObserver implementation.
func (r *AdapterRegistry) ObserveWindows(ctx context.Context, gw CPAGateway, res PoolResource) ([]ObservedWindow, error) {
	obs, err := r.ObserveQuota(ctx, gw, res)
	if err != nil {
		if errors.Is(err, ErrQuotaUnsupported) {
			return nil, nil
		}
		return nil, err
	}
	return obs.Windows, nil
}

func (r *AdapterRegistry) ResetQuota(ctx context.Context, gw CPAGateway, res PoolResource, opts map[string]any) (QuotaResetResult, error) {
	if gw != nil && strings.TrimSpace(res.RouteAuthIndex) != "" {
		if body, handled, err := gw.ResetPluginQuota(ctx, res.RouteAuthIndex, res.RouteProvider); handled {
			if err != nil {
				return QuotaResetResult{}, err
			}
			return QuotaResetResult{Success: true, Message: string(body)}, nil
		}
	}
	adapter := r.For(res.Provider)
	resetter, ok := adapter.(QuotaResetter)
	if !ok {
		return QuotaResetResult{}, fmt.Errorf("provider %q does not support quota reset", res.Provider)
	}
	return resetter.ResetQuota(ctx, gw, res, opts)
}

// parseCPAPluginQuotaWindows extracts standardized ObservedWindow items from CPA v8
// /v0/management/quota/fetch JSON (groups[].buckets[]).
func parseCPAPluginQuotaWindows(raw []byte) []ObservedWindow {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		Groups []struct {
			DisplayName string `json:"display_name"`
			Buckets     []struct {
				Window            string  `json:"window"`
				RemainingFraction float64 `json:"remaining_fraction"`
				ResetTime         string  `json:"reset_time"`
				Description       string  `json:"description"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	var out []ObservedWindow
	for _, g := range payload.Groups {
		for _, b := range g.Buckets {
			rem := b.RemainingFraction * 100
			if rem < 0 {
				rem = 0
			}
			if rem > 100 {
				rem = 100
			}
			label := strings.TrimSpace(b.Window)
			if label == "" {
				label = strings.TrimSpace(g.DisplayName)
			}
			wKey := ClassifyWindowKey(0, label, b.Window)
			if wKey == "" {
				continue
			}
			periodSec := int64(0)
			switch wKey {
			case Window5h:
				periodSec = FiveHourPeriodSeconds
			case WindowDaily:
				periodSec = DailyPeriodSeconds
			case WindowWeekly:
				periodSec = WeeklyPeriodSeconds
			}
			resetMS := parseTimeMS(b.ResetTime)
			cycleStart := int64(0)
			if resetMS > 0 && periodSec > 0 {
				cycleStart = resetMS - periodSec*1000
			}
			out = append(out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      label,
				RemainingPercent: RoundUSD(rem, 4),
				UsedPercent:      RoundUSD(100-rem, 4),
				PeriodSeconds:    periodSec,
				CycleStartMS:     cycleStart,
				CycleEndMS:       resetMS,
				ResetAtMS:        resetMS,
			})
		}
	}
	return out
}

// baseCredentialNormalize creates a standard PoolResource from a RawAuthFile.
func baseCredentialNormalize(provider string, caps ProviderCapabilities, raw RawAuthFile) PoolResource {
	now := time.Now()
	normProv := provider
	if normProv == "" {
		normProv = NormalizeProviderName(raw.Provider)
	}
	if normProv == "" {
		normProv = "unknown"
	}
	status := StatusActive
	if raw.Disabled {
		status = StatusDisabled
	}
	displayName := strings.TrimSpace(raw.Account)
	if displayName == "" {
		displayName = strings.TrimSpace(raw.Name)
	}
	if displayName == "" {
		displayName = strings.TrimSpace(raw.AuthIndex)
	}
	credID := strings.TrimSpace(raw.ID)
	if raw.Raw != nil {
		if rid := mapText(raw.Raw, "id", "runtime_id"); rid != "" {
			credID = rid
		}
	}
	meta := map[string]any{}
	if strings.TrimSpace(raw.Plan) != "" {
		meta["plan"] = strings.TrimSpace(raw.Plan)
	}
	if raw.SubscriptionActiveUntil != nil && strings.TrimSpace(*raw.SubscriptionActiveUntil) != "" {
		meta["subscription_active_until"] = strings.TrimSpace(*raw.SubscriptionActiveUntil)
	}
	if strings.TrimSpace(raw.Status) != "" {
		meta["cpa_status"] = strings.TrimSpace(raw.Status)
	}
	if strings.TrimSpace(raw.StatusMessage) != "" {
		meta["cpa_status_message"] = strings.TrimSpace(raw.StatusMessage)
	}
	if raw.Raw != nil {
		if proj := mapText(raw.Raw, "project_id", "project"); proj != "" {
			meta["project_id"] = proj
		}
		if acctID, conflict := extractCodexAccountID(raw.Raw); conflict {
			meta["account_id_conflict"] = true
		} else if acctID != "" {
			meta["account_id"] = acctID
		}
	}
	routeProvider := strings.ToLower(strings.TrimSpace(raw.Provider))
	if routeProvider == "" {
		routeProvider = normProv
	}
	return PoolResource{
		ResourceKey:         ResourceKeyForCredential(normProv, raw.AuthIndex, credID, raw.Name),
		Kind:                KindCredential,
		Provider:            normProv,
		DisplayName:         displayName,
		Account:             strings.TrimSpace(raw.Account),
		Status:              status,
		Priority:            raw.Priority,
		Note:                strings.TrimSpace(raw.Note),
		RuntimeOnly:         raw.RuntimeOnly,
		RouteProvider:       routeProvider,
		RouteAuthIndex:      strings.TrimSpace(raw.AuthIndex),
		RouteCredentialID:   credID,
		RouteCredentialName: strings.TrimSpace(raw.Name),
		Capabilities:        caps,
		Metadata:            meta,
		LastSyncedAt:        now,
		UpdatedAt:           now,
	}
}

func baseCredentialMatchUsage(res PoolResource, usage UsageIdentity, acceptedProviders ...string) bool {
	uProv := strings.ToLower(strings.TrimSpace(usage.Provider))
	provMatch := false
	for _, p := range acceptedProviders {
		if uProv == p {
			provMatch = true
			break
		}
	}
	if !provMatch && uProv != strings.ToLower(res.Provider) && uProv != strings.ToLower(res.RouteProvider) {
		return false
	}
	if res.RouteAuthIndex != "" && usage.AuthIndex != "" && strings.EqualFold(res.RouteAuthIndex, strings.TrimSpace(usage.AuthIndex)) {
		return true
	}
	if res.RouteCredentialID != "" && usage.AuthName != "" && strings.EqualFold(res.RouteCredentialID, strings.TrimSpace(usage.AuthName)) {
		return true
	}
	if res.RouteCredentialName != "" && usage.AuthName != "" && strings.EqualFold(res.RouteCredentialName, strings.TrimSpace(usage.AuthName)) {
		return true
	}
	return false
}

func baseCredentialRouteTarget(res PoolResource, planID int, planName string, remainingUSD float64) RouteTarget {
	return RouteTarget{
		PlanID:         planID,
		PlanName:       planName,
		ResourceKey:    res.ResourceKey,
		ResourceKind:   KindCredential,
		Provider:       res.RouteProvider,
		CredentialID:   res.RouteCredentialID,
		CredentialName: res.RouteCredentialName,
		AuthIndex:      res.RouteAuthIndex,
		RemainingUSD:   remainingUSD,
	}
}
