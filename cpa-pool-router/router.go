package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	pluginName    = "cpa-pool-router"
	pluginVersion = "1.0.0"
	schemaVersion = 8
)

type PluginConfig struct {
	Enabled             bool
	RulesURL            string
	SyncToken           string
	PollIntervalSeconds int
	DefaultAllowUnbound bool
	DelegateBuiltin     string
}

func defaultPluginConfig() PluginConfig {
	return PluginConfig{
		Enabled:             true,
		PollIntervalSeconds: 15,
		DefaultAllowUnbound: false,
		DelegateBuiltin:     "round-robin",
	}
}

func parsePluginConfigYAML(raw []byte) PluginConfig {
	cfg := defaultPluginConfig()
	lines := strings.Split(string(raw), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, "#"); idx > 0 {
			before := line[:idx]
			if strings.Count(before, `"`)%2 == 0 && strings.Count(before, `'`)%2 == 0 {
				line = strings.TrimSpace(before)
			}
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			if unq, err := strconv.Unquote(val); err == nil {
				val = unq
			} else {
				val = val[1 : len(val)-1]
			}
		}
		switch key {
		case "enabled":
			if b, err := strconv.ParseBool(strings.ToLower(val)); err == nil {
				cfg.Enabled = b
			}
		case "rules_url":
			cfg.RulesURL = strings.TrimSpace(val)
		case "sync_token":
			cfg.SyncToken = strings.TrimSpace(val)
		case "poll_interval_seconds":
			if n, err := strconv.Atoi(val); err == nil && n >= 3 {
				cfg.PollIntervalSeconds = n
			}
		case "default_allow_unbound":
			if b, err := strconv.ParseBool(strings.ToLower(val)); err == nil {
				cfg.DefaultAllowUnbound = b
			}
		case "delegate_builtin":
			v := strings.ToLower(strings.TrimSpace(val))
			if v == "round-robin" || v == "fill-first" {
				cfg.DelegateBuiltin = v
			}
		}
	}
	return cfg
}

type RouterRuleTarget struct {
	PlanID         int     `json:"plan_id"`
	PlanName       string  `json:"plan_name"`
	ResourceKey    string  `json:"resource_key"`
	ResourceKind   string  `json:"resource_kind"`
	Provider       string  `json:"provider"`
	CredentialID   string  `json:"credential_id,omitempty"`
	CredentialName string  `json:"credential_name,omitempty"`
	AuthIndex      string  `json:"auth_index,omitempty"`
	CompatName     string  `json:"compat_name,omitempty"`
	RemainingUSD   float64 `json:"remaining_usd"`
	// AllowedModels limits the target to these models; empty allows every model.
	// A trailing "*" matches by prefix.
	AllowedModels []string `json:"allowed_models,omitempty"`
}

type RouterKeyRule struct {
	UserID   int                `json:"user_id"`
	Username string             `json:"username"`
	Targets  []RouterRuleTarget `json:"targets"`
}

type RouterRulesSnapshot struct {
	Version             int64                    `json:"version"`
	GeneratedAt         string                   `json:"generated_at"`
	DefaultAllowUnbound bool                     `json:"default_allow_unbound"`
	Keys                map[string]RouterKeyRule `json:"keys"`
}

type SchedulerOptions struct {
	Headers  map[string][]string `json:"Headers"`
	Metadata map[string]any      `json:"Metadata"`
}

type SchedulerAuthCandidate struct {
	ID         string            `json:"ID"`
	Provider   string            `json:"Provider"`
	Priority   int               `json:"Priority"`
	Status     string            `json:"Status"`
	Attributes map[string]string `json:"Attributes"`
	Metadata   map[string]any    `json:"Metadata"`
}

type SchedulerPickRequest struct {
	Provider   string                   `json:"Provider"`
	Providers  []string                 `json:"Providers"`
	Model      string                   `json:"Model"`
	Stream     bool                     `json:"Stream"`
	Options    SchedulerOptions         `json:"Options"`
	Candidates []SchedulerAuthCandidate `json:"Candidates"`
}

type SchedulerPickResponse struct {
	AuthID            string   `json:"AuthID,omitempty"`
	DelegateBuiltin   string   `json:"DelegateBuiltin,omitempty"`
	Handled           bool     `json:"Handled"`
	Reject            bool     `json:"Reject,omitempty"`
	RejectReason      string   `json:"RejectReason,omitempty"`
	RejectCode        string   `json:"RejectCode,omitempty"`
	ExcludeCandidates []string `json:"ExcludeCandidates,omitempty"`
}

type RequestInterceptRequest struct {
	RequestID      string              `json:"RequestID"`
	SourceFormat   string              `json:"SourceFormat"`
	Model          string              `json:"Model"`
	RequestedModel string              `json:"RequestedModel"`
	Stream         bool                `json:"Stream"`
	Headers        map[string][]string `json:"Headers"`
	CallerScope    string              `json:"CallerScope"`
	Metadata       map[string]any      `json:"Metadata"`
}

type RequestInterceptResponse struct {
	Terminate       bool                `json:"Terminate,omitempty"`
	StatusCode      int                 `json:"StatusCode,omitempty"`
	ResponseHeaders map[string][]string `json:"ResponseHeaders,omitempty"`
	ResponseBody    []byte              `json:"ResponseBody,omitempty"`
}

type ManagementRequest struct {
	Method  string              `json:"Method"`
	Path    string              `json:"Path"`
	Headers map[string][]string `json:"Headers"`
	Body    []byte              `json:"Body"`
}

type ManagementResponse struct {
	StatusCode int                 `json:"StatusCode"`
	Headers    map[string][]string `json:"Headers,omitempty"`
	Body       []byte              `json:"Body,omitempty"`
}

type syncStatus struct {
	LastSyncAt    string
	LastSyncError string
	ETag          string
	SyncedOnce    bool
}

type credMatcher struct {
	ids         map[string]struct{}
	names       map[string]struct{}
	authIndices map[string]struct{}
}

// targetMatcher indexes the resources of a set of targets for O(1) candidate lookups.
type targetMatcher struct {
	credsByProvider map[string]*credMatcher
	providers       map[string]struct{}
	compatNames     map[string]struct{}
}

// modelSet is a compiled AllowedModels list.
type modelSet struct {
	exact    map[string]struct{}
	prefixes []string
}

func compileModelSet(models []string) (modelSet, string) {
	set := modelSet{exact: map[string]struct{}{}}
	keys := make([]string, 0, len(models))
	for _, raw := range models {
		m := normalizeModelName(raw)
		if m == "" {
			continue
		}
		if strings.HasSuffix(m, "*") {
			set.prefixes = append(set.prefixes, strings.TrimSuffix(m, "*"))
		} else {
			set.exact[m] = struct{}{}
		}
		keys = append(keys, m)
	}
	sort.Strings(keys)
	return set, strings.Join(keys, "\x00")
}

func (s modelSet) allows(model string) bool {
	m := normalizeModelName(model)
	if m == "" {
		// Without a model name there is nothing to restrict on.
		return true
	}
	if _, ok := s.exact[m]; ok {
		return true
	}
	for _, p := range s.prefixes {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

// normalizeModelName lower-cases a model name and drops a reasoning suffix
// such as "(high)", so "gpt-6.2-sol(high)" matches "gpt-6.2-sol".
func normalizeModelName(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '('); i > 0 && strings.HasSuffix(m, ")") {
		m = strings.TrimSpace(m[:i])
	}
	return m
}

type scopedMatcher struct {
	models modelSet
	targetMatcher
}

type compiledKeyRule struct {
	hasTargets bool
	// anyModel is true when at least one target allows every model.
	anyModel bool
	targetMatcher
	// scoped holds targets limited to specific models, grouped by model list.
	scoped []*scopedMatcher
}

// allowsModel reports whether any target of the rule may serve model.
func (r *compiledKeyRule) allowsModel(model string) bool {
	if r.anyModel {
		return true
	}
	for _, sm := range r.scoped {
		if sm.models.allows(model) {
			return true
		}
	}
	return false
}

type compiledSnapshot struct {
	Raw           RouterRulesSnapshot
	Synced        bool
	EligibleCount int
	Compiled      map[string]compiledKeyRule
}

var (
	errBodyUnboundAPIKey      = []byte(`{"error":{"code":"unbound_api_key","message":"API key is not bound to any user plan","type":"permission_error"}}`)
	errBodyPlanQuotaExhausted = []byte(`{"error":{"code":"plan_quota_exhausted","message":"All assigned plans are exhausted or inactive","type":"permission_error"}}`)
	errBodyModelNotAllowed    = []byte(`{"error":{"code":"model_not_allowed","message":"The requested model is not included in any assigned plan","type":"permission_error"}}`)
)

func normalizeProviderAlias(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case "openai", "openai-codex":
		return "codex"
	case "anthropic":
		return "claude"
	case "grok":
		return "xai"
	default:
		return p
	}
}

func compileSnapshot(snap RouterRulesSnapshot, synced bool) *compiledSnapshot {
	if snap.Keys == nil {
		snap.Keys = map[string]RouterKeyRule{}
	}
	compiled := make(map[string]compiledKeyRule, len(snap.Keys))
	eligibleCount := 0
	for scope, rule := range snap.Keys {
		cr := compiledKeyRule{hasTargets: len(rule.Targets) > 0}
		if cr.hasTargets {
			eligibleCount++
			scopedByKey := map[string]*scopedMatcher{}
			for _, t := range rule.Targets {
				dst := &cr.targetMatcher
				if set, key := compileModelSet(t.AllowedModels); key != "" {
					sm := scopedByKey[key]
					if sm == nil {
						sm = &scopedMatcher{models: set}
						scopedByKey[key] = sm
						cr.scoped = append(cr.scoped, sm)
					}
					dst = &sm.targetMatcher
				} else {
					cr.anyModel = true
				}
				kind := strings.ToLower(strings.TrimSpace(t.ResourceKind))
				if kind == "credential" {
					rawProv := strings.ToLower(strings.TrimSpace(t.Provider))
					normProv := normalizeProviderAlias(rawProv)
					if normProv == "" {
						continue
					}
					if dst.credsByProvider == nil {
						dst.credsByProvider = map[string]*credMatcher{}
					}
					addToMatcher := func(provKey string) {
						if provKey == "" {
							return
						}
						m := dst.credsByProvider[provKey]
						if m == nil {
							m = &credMatcher{}
							dst.credsByProvider[provKey] = m
						}
						id := strings.ToLower(strings.TrimSpace(t.CredentialID))
						name := strings.ToLower(strings.TrimSpace(t.CredentialName))
						idx := strings.ToLower(strings.TrimSpace(t.AuthIndex))
						if id != "" {
							if m.ids == nil {
								m.ids = map[string]struct{}{}
							}
							m.ids[id] = struct{}{}
						}
						// Only index file name when CredentialID does not distinguish a virtual/shared-file entry.
						if name != "" && (id == "" || id == name) {
							if m.ids == nil {
								m.ids = map[string]struct{}{}
							}
							if m.names == nil {
								m.names = map[string]struct{}{}
							}
							m.ids[name] = struct{}{}
							m.names[name] = struct{}{}
						}
						if idx != "" {
							if m.ids == nil {
								m.ids = map[string]struct{}{}
							}
							if m.authIndices == nil {
								m.authIndices = map[string]struct{}{}
							}
							m.ids[idx] = struct{}{}
							m.authIndices[idx] = struct{}{}
						}
					}
					addToMatcher(normProv)
					if rawProv != "" && rawProv != normProv {
						addToMatcher(rawProv)
					}
				} else {
					// Provider-level resource (OpenAI-compatible or API-key provider section).
					idx := strings.ToLower(strings.TrimSpace(t.AuthIndex))
					if idx != "" {
						// Scoped API-key provider: match ONLY this exact auth_index under its provider,
						// never wildcard the whole provider namespace.
						rawProv := strings.ToLower(strings.TrimSpace(t.Provider))
						normProv := normalizeProviderAlias(rawProv)
						addProviderIdx := func(provKey string) {
							if provKey == "" {
								return
							}
							if dst.credsByProvider == nil {
								dst.credsByProvider = map[string]*credMatcher{}
							}
							m := dst.credsByProvider[provKey]
							if m == nil {
								m = &credMatcher{}
								dst.credsByProvider[provKey] = m
							}
							if m.ids == nil {
								m.ids = map[string]struct{}{}
							}
							if m.authIndices == nil {
								m.authIndices = map[string]struct{}{}
							}
							m.ids[idx] = struct{}{}
							m.authIndices[idx] = struct{}{}
						}
						addProviderIdx(normProv)
						if rawProv != "" && rawProv != normProv {
							addProviderIdx(rawProv)
						}
						continue
					}
					if dst.providers == nil {
						dst.providers = map[string]struct{}{}
					}
					if prov := strings.ToLower(strings.TrimSpace(t.Provider)); prov != "" {
						dst.providers[prov] = struct{}{}
						if norm := normalizeProviderAlias(prov); norm != "" {
							dst.providers[norm] = struct{}{}
						}
					}
					if name := strings.ToLower(strings.TrimSpace(t.CompatName)); name != "" {
						dst.providers[name] = struct{}{}
						dst.providers["openai-compatible-"+name] = struct{}{}
						if dst.compatNames == nil {
							dst.compatNames = map[string]struct{}{}
						}
						dst.compatNames[name] = struct{}{}
					}
				}
			}
		}
		compiled[scope] = cr
	}
	return &compiledSnapshot{
		Raw:           snap,
		Synced:        synced,
		EligibleCount: eligibleCount,
		Compiled:      compiled,
	}
}

func candidateAttr(c SchedulerAuthCandidate, keys ...string) string {
	for _, k := range keys {
		if c.Attributes != nil {
			if v := strings.TrimSpace(c.Attributes[k]); v != "" {
				return strings.ToLower(v)
			}
		}
		if c.Metadata != nil {
			if raw, ok := c.Metadata[k]; ok && raw != nil {
				if s, ok := raw.(string); ok {
					if v := strings.TrimSpace(s); v != "" {
						return strings.ToLower(v)
					}
				}
			}
		}
	}
	return ""
}

// candidateUnavailable reports whether CPA marked the candidate disabled.
//
// CPA only offers candidates that pass its own cooldown and quota checks, so
// the router must not second-guess availability. In particular CPA leaves an
// auth in status "error" after any failed call until the next success: treating
// that as unavailable would reject every request and the auth could never
// recover.
func candidateUnavailable(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "disabled")
}

// candidateMatchesCompiledRule reports whether the rule lets candidate c serve model.
func candidateMatchesCompiledRule(c SchedulerAuthCandidate, rule *compiledKeyRule, model string) bool {
	if candidateUnavailable(c.Status) {
		return false
	}
	if rule.anyModel && candidateMatchesTargets(c, &rule.targetMatcher) {
		return true
	}
	for _, sm := range rule.scoped {
		if sm.models.allows(model) && candidateMatchesTargets(c, &sm.targetMatcher) {
			return true
		}
	}
	return false
}

func candidateMatchesTargets(c SchedulerAuthCandidate, rule *targetMatcher) bool {
	cProvider := strings.ToLower(strings.TrimSpace(c.Provider))
	normProvider := normalizeProviderAlias(cProvider)

	// 1. Check credential-level / auth_index-scoped allowlist for this candidate's provider.
	if len(rule.credsByProvider) > 0 {
		m := rule.credsByProvider[cProvider]
		if m == nil && normProvider != cProvider {
			m = rule.credsByProvider[normProvider]
		}
		if m != nil {
			candAuthIdx := candidateAttr(c, "auth_index", "authIndex")
			if candAuthIdx != "" && len(m.authIndices) > 0 {
				// Strict auth_index isolation: if the candidate advertises an auth_index
				// and the rule carries auth_index allowlists, require an exact auth_index match
				// and never fall back to shared file_name/source/ID.
				if _, ok := m.authIndices[candAuthIdx]; ok {
					return true
				}
			} else {
				if cID := strings.ToLower(strings.TrimSpace(c.ID)); cID != "" {
					if _, ok := m.ids[cID]; ok {
						return true
					}
				}
				if len(m.names) > 0 {
					if fn := candidateAttr(c, "file_name", "fileName"); fn != "" {
						if _, ok := m.names[fn]; ok {
							return true
						}
					}
					if src := candidateAttr(c, "source"); src != "" {
						if _, ok := m.names[src]; ok {
							return true
						}
					}
				}
			}
		}
	}

	// 2. Check provider-level allowlist (OpenAI-compatible providers & unscoped API-key providers).
	if len(rule.providers) > 0 {
		if _, ok := rule.providers[cProvider]; ok {
			return true
		}
		if normProvider != cProvider {
			if _, ok := rule.providers[normProvider]; ok {
				return true
			}
		}
	}
	if len(rule.compatNames) > 0 {
		if cn := candidateAttr(c, "compat_name", "compatName"); cn != "" {
			if _, ok := rule.compatNames[cn]; ok {
				return true
			}
		}
	}
	return false
}

type RouterEngine struct {
	cfg      atomic.Pointer[PluginConfig]
	snapshot atomic.Pointer[compiledSnapshot]

	mu     sync.Mutex
	status syncStatus
	cancel context.CancelFunc
	wg     sync.WaitGroup
	client *http.Client
}

func NewRouterEngine() *RouterEngine {
	e := &RouterEngine{
		client: &http.Client{Timeout: 8 * time.Second},
	}
	def := defaultPluginConfig()
	e.cfg.Store(&def)
	e.snapshot.Store(compileSnapshot(RouterRulesSnapshot{
		DefaultAllowUnbound: false,
		Keys:                map[string]RouterKeyRule{},
	}, false))
	return e
}

func (e *RouterEngine) Configure(cfg PluginConfig) {
	e.Stop()
	cp := cfg
	e.cfg.Store(&cp)
	if !cp.Enabled || cp.RulesURL == "" {
		return
	}
	// Warm up synchronously with a short deadline so rules are hot immediately
	// after plugin registration, eliminating the cold-start rejection window.
	warmCtx, warmCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_ = e.PullOnce(warmCtx)
	warmCancel()

	ctx, cancel := context.WithCancel(context.Background())
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()
	e.wg.Add(1)
	go e.pollLoop(ctx, cp)
}

func (e *RouterEngine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
		e.wg.Wait()
	}
}

func (e *RouterEngine) isSyncedOnce() bool {
	e.mu.Lock()
	synced := e.status.SyncedOnce
	e.mu.Unlock()
	return synced
}

func (e *RouterEngine) pollLoop(ctx context.Context, cfg PluginConfig) {
	defer e.wg.Done()
	interval := time.Duration(cfg.PollIntervalSeconds) * time.Second
	if interval < 3*time.Second {
		interval = 3 * time.Second
	}
	retryInterval := 2 * time.Second
	if interval < retryInterval {
		retryInterval = interval
	}
	for {
		wait := interval
		if !e.isSyncedOnce() {
			wait = retryInterval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			_ = e.PullOnce(ctx)
		}
	}
}

func (e *RouterEngine) ApplySnapshot(snap RouterRulesSnapshot, etag string) {
	e.applySnapshotWithSource(snap, etag, true)
}

func (e *RouterEngine) applySnapshotWithSource(snap RouterRulesSnapshot, etag string, fromPull bool) bool {
	if !fromPull {
		if cur := e.snapshot.Load(); cur != nil && cur.Synced && snap.Version > 0 && cur.Raw.Version > 0 && snap.Version < cur.Raw.Version {
			return false
		}
	}
	compiled := compileSnapshot(snap, true)
	e.snapshot.Store(compiled)
	e.mu.Lock()
	e.status.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	e.status.LastSyncError = ""
	if etag != "" {
		e.status.ETag = etag
	} else if !fromPull {
		// Push without an explicit ETag invalidates any older pull ETag.
		e.status.ETag = ""
	}
	e.status.SyncedOnce = true
	e.mu.Unlock()
	return true
}

func (e *RouterEngine) PullOnce(ctx context.Context) error {
	cfg := e.cfg.Load()
	if cfg == nil || strings.TrimSpace(cfg.RulesURL) == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.RulesURL, nil)
	if err != nil {
		e.recordSyncError(err.Error())
		return err
	}
	if cfg.SyncToken != "" {
		req.Header.Set("X-Router-Token", cfg.SyncToken)
	}
	e.mu.Lock()
	etag := e.status.ETag
	e.mu.Unlock()
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.recordSyncError(err.Error())
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		e.mu.Lock()
		e.status.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
		e.status.LastSyncError = ""
		e.status.SyncedOnce = true
		e.mu.Unlock()
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("HTTP %d from %s", resp.StatusCode, cfg.RulesURL)
		e.recordSyncError(msg)
		return fmt.Errorf("%s", msg)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		e.recordSyncError(err.Error())
		return err
	}
	var snap RouterRulesSnapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		e.recordSyncError("invalid snapshot JSON: " + err.Error())
		return err
	}
	e.ApplySnapshot(snap, strings.TrimSpace(resp.Header.Get("ETag")))
	return nil
}

func (e *RouterEngine) recordSyncError(msg string) {
	e.mu.Lock()
	e.status.LastSyncError = msg
	e.mu.Unlock()
}

func computeCallerScope(apiKey string) string {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("cli-proxy-api:caller-scope:v1\x00" + apiKey))
	return hex.EncodeToString(sum[:])
}

func headerFirstValue(headers map[string][]string, name string) string {
	for k, vals := range headers {
		if !strings.EqualFold(strings.TrimSpace(k), name) {
			continue
		}
		for _, raw := range vals {
			if v := strings.TrimSpace(raw); v != "" {
				return v
			}
		}
	}
	return ""
}

func resolveCallerScope(explicit string, metadata map[string]any, headers map[string][]string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if metadata != nil {
		if raw, ok := metadata["caller_scope"].(string); ok && strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw)
		}
	}
	// Deterministic precedence when falling back to HTTP headers.
	if v := headerFirstValue(headers, "authorization"); v != "" {
		if strings.HasPrefix(strings.ToLower(v), "bearer ") {
			return computeCallerScope(strings.TrimSpace(v[7:]))
		}
		return computeCallerScope(v)
	}
	if v := headerFirstValue(headers, "x-api-key"); v != "" {
		return computeCallerScope(v)
	}
	if v := headerFirstValue(headers, "x-goog-api-key"); v != "" {
		return computeCallerScope(v)
	}
	return ""
}

func (e *RouterEngine) effectiveAllowUnbound(snap *compiledSnapshot, cfg *PluginConfig) bool {
	if snap != nil && snap.Synced {
		return snap.Raw.DefaultAllowUnbound
	}
	if cfg != nil {
		return cfg.DefaultAllowUnbound
	}
	return false
}

func (e *RouterEngine) InterceptBefore(req RequestInterceptRequest) RequestInterceptResponse {
	cfg := e.cfg.Load()
	if cfg != nil && !cfg.Enabled {
		return RequestInterceptResponse{}
	}
	snap := e.snapshot.Load()
	scope := resolveCallerScope(req.CallerScope, req.Metadata, req.Headers)
	if snap == nil {
		if e.effectiveAllowUnbound(nil, cfg) {
			return RequestInterceptResponse{}
		}
		return rejectStaticHTTP403(errBodyUnboundAPIKey)
	}
	rule, found := snap.Compiled[scope]
	if !found {
		if e.effectiveAllowUnbound(snap, cfg) {
			return RequestInterceptResponse{}
		}
		return rejectStaticHTTP403(errBodyUnboundAPIKey)
	}
	if !rule.hasTargets {
		return rejectStaticHTTP403(errBodyPlanQuotaExhausted)
	}
	model := req.Model
	if strings.TrimSpace(model) == "" {
		model = req.RequestedModel
	}
	if !rule.allowsModel(model) {
		return rejectStaticHTTP403(errBodyModelNotAllowed)
	}
	return RequestInterceptResponse{}
}

func rejectStaticHTTP403(body []byte) RequestInterceptResponse {
	return RequestInterceptResponse{
		Terminate:  true,
		StatusCode: http.StatusForbidden,
		ResponseHeaders: map[string][]string{
			"Content-Type": {"application/json; charset=utf-8"},
		},
		ResponseBody: body,
	}
}

func (e *RouterEngine) Pick(req SchedulerPickRequest) SchedulerPickResponse {
	cfg := e.cfg.Load()
	if cfg != nil && !cfg.Enabled {
		return SchedulerPickResponse{Handled: false}
	}
	snap := e.snapshot.Load()
	scope := resolveCallerScope("", req.Options.Metadata, req.Options.Headers)
	if snap == nil {
		if e.effectiveAllowUnbound(nil, cfg) {
			return SchedulerPickResponse{Handled: false}
		}
		return SchedulerPickResponse{
			Handled:      true,
			Reject:       true,
			RejectCode:   "unbound_api_key",
			RejectReason: "API key is not bound to any user plan",
		}
	}
	rule, found := snap.Compiled[scope]
	if !found {
		if e.effectiveAllowUnbound(snap, cfg) {
			return SchedulerPickResponse{Handled: false}
		}
		return SchedulerPickResponse{
			Handled:      true,
			Reject:       true,
			RejectCode:   "unbound_api_key",
			RejectReason: "API key is not bound to any user plan",
		}
	}
	if !rule.hasTargets {
		return SchedulerPickResponse{
			Handled:      true,
			Reject:       true,
			RejectCode:   "plan_quota_exhausted",
			RejectReason: "All assigned plans are exhausted or inactive",
		}
	}

	if !rule.allowsModel(req.Model) {
		return SchedulerPickResponse{
			Handled:      true,
			Reject:       true,
			RejectCode:   "model_not_allowed",
			RejectReason: "The requested model is not included in any assigned plan",
		}
	}

	var firstMatchedID string
	matchedCount := 0
	var excluded []string
	for _, cand := range req.Candidates {
		if candidateMatchesCompiledRule(cand, &rule, req.Model) {
			if matchedCount == 0 {
				firstMatchedID = cand.ID
			}
			matchedCount++
		} else {
			if excluded == nil {
				excluded = make([]string, 0, len(req.Candidates))
			}
			excluded = append(excluded, cand.ID)
		}
	}

	if matchedCount == 0 {
		return SchedulerPickResponse{
			Handled:      true,
			Reject:       true,
			RejectCode:   "auth_unavailable",
			RejectReason: "No eligible plan credential or provider available for this request",
		}
	}
	if matchedCount == 1 {
		return SchedulerPickResponse{
			Handled: true,
			AuthID:  firstMatchedID,
		}
	}
	delegate := "round-robin"
	if cfg != nil && (cfg.DelegateBuiltin == "round-robin" || cfg.DelegateBuiltin == "fill-first") {
		delegate = cfg.DelegateBuiltin
	}
	return SchedulerPickResponse{
		Handled:           true,
		DelegateBuiltin:   delegate,
		ExcludeCandidates: excluded,
	}
}

func (e *RouterEngine) HandleManagement(req ManagementRequest) ManagementResponse {
	path := strings.TrimRight(strings.TrimSpace(req.Path), "/")
	switch {
	case strings.HasSuffix(path, "/status") && strings.EqualFold(req.Method, http.MethodGet):
		cfg := e.cfg.Load()
		snap := e.snapshot.Load()
		e.mu.Lock()
		st := e.status
		e.mu.Unlock()
		keyCount := 0
		eligibleCount := 0
		version := int64(0)
		if snap != nil {
			version = snap.Raw.Version
			keyCount = len(snap.Raw.Keys)
			eligibleCount = snap.EligibleCount
		}
		body, _ := json.Marshal(map[string]any{
			"plugin":                pluginName,
			"version":               pluginVersion,
			"enabled":               cfg == nil || cfg.Enabled,
			"rules_version":         version,
			"key_count":             keyCount,
			"eligible_key_count":    eligibleCount,
			"default_allow_unbound": e.effectiveAllowUnbound(snap, cfg),
			"synced_once":           st.SyncedOnce,
			"last_sync_at":          st.LastSyncAt,
			"last_sync_error":       st.LastSyncError,
		})
		return ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
			Body:       body,
		}

	case strings.HasSuffix(path, "/sync") && strings.EqualFold(req.Method, http.MethodPost):
		cfg := e.cfg.Load()
		if cfg != nil && cfg.SyncToken != "" {
			var provided string
			for k, vals := range req.Headers {
				if strings.EqualFold(k, "X-Router-Token") && len(vals) > 0 {
					provided = strings.TrimSpace(vals[0])
					break
				}
			}
			if subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.SyncToken)) != 1 {
				return ManagementResponse{
					StatusCode: http.StatusUnauthorized,
					Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
					Body:       []byte(`{"error":"invalid router sync token"}`),
				}
			}
		}
		ignoredStale := false
		if len(req.Body) > 0 {
			var snap RouterRulesSnapshot
			if err := json.Unmarshal(req.Body, &snap); err != nil {
				return ManagementResponse{
					StatusCode: http.StatusBadRequest,
					Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
					Body:       []byte(`{"error":"invalid rules snapshot payload"}`),
				}
			}
			pushETag := headerFirstValue(req.Headers, "x-router-etag")
			forceApply := strings.EqualFold(headerFirstValue(req.Headers, "x-router-force"), "true")
			ignoredStale = !e.applySnapshotWithSource(snap, pushETag, forceApply)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			err := e.PullOnce(ctx)
			cancel()
			if err != nil {
				body, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
				return ManagementResponse{
					StatusCode: http.StatusBadGateway,
					Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
					Body:       body,
				}
			}
		}
		snap := e.snapshot.Load()
		body, _ := json.Marshal(map[string]any{
			"ok":            true,
			"ignored_stale": ignoredStale,
			"rules_version": snap.Raw.Version,
			"key_count":     len(snap.Raw.Keys),
		})
		return ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
			Body:       body,
		}

	default:
		return ManagementResponse{
			StatusCode: http.StatusNotFound,
			Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
			Body:       []byte(`{"error":"not found"}`),
		}
	}
}
