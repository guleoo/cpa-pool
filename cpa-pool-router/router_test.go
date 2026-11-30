package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRouterEngineMultiProviderPlanRoutingAndStrictIsolation(t *testing.T) {
	engine := NewRouterEngine()
	defer engine.Stop()

	aliceKey := "sk-alice-key-123"
	bobKey := "sk-bob-key-456"
	unboundKey := "sk-unbound-key-999"

	aliceScope := computeCallerScope(aliceKey)
	bobScope := computeCallerScope(bobKey)
	unboundScope := computeCallerScope(unboundKey)

	engine.ApplySnapshot(RouterRulesSnapshot{
		Version:             5,
		DefaultAllowUnbound: false,
		Keys: map[string]RouterKeyRule{
			aliceScope: {
				UserID:   1,
				Username: "alice",
				Targets: []RouterRuleTarget{
					{
						PlanID:         1,
						ResourceKey:    "cred:codex:idx-a",
						ResourceKind:   "credential",
						Provider:       "codex",
						CredentialID:   "codex-a.json",
						CredentialName: "codex-a.json",
						AuthIndex:      "idx-a",
						RemainingUSD:   12.0,
					},
					{
						PlanID:         2,
						ResourceKey:    "cred:claude:idx-cl-1",
						ResourceKind:   "credential",
						Provider:       "claude",
						CredentialID:   "claude-1.json",
						CredentialName: "claude-1.json",
						AuthIndex:      "idx-cl-1",
						RemainingUSD:   15.0,
					},
					{
						PlanID:       3,
						ResourceKey:  "provider:openai-compatible-openrouter",
						ResourceKind: "provider",
						Provider:     "openai-compatible-openrouter",
						CompatName:   "openrouter",
						RemainingUSD: 8.0,
					},
				},
			},
			bobScope: {
				UserID:   2,
				Username: "bob",
				Targets:  []RouterRuleTarget{}, // all plans exhausted
			},
		},
	}, `"v5"`)

	// 1. Unbound key is rejected by default in InterceptBefore (403) and Scheduler.Pick.
	ibUnbound := engine.InterceptBefore(RequestInterceptRequest{CallerScope: unboundScope})
	if !ibUnbound.Terminate || ibUnbound.StatusCode != http.StatusForbidden {
		t.Fatalf("unbound key not rejected in InterceptBefore: %+v", ibUnbound)
	}
	pickUnbound := engine.Pick(SchedulerPickRequest{
		Options: SchedulerOptions{Metadata: map[string]any{"caller_scope": unboundScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "codex-a.json", Provider: "codex"},
		},
	})
	if !pickUnbound.Handled || !pickUnbound.Reject || pickUnbound.RejectCode != "unbound_api_key" {
		t.Fatalf("unbound key not rejected in Pick: %+v", pickUnbound)
	}

	// 2. Exhausted user (bob) is rejected with plan_quota_exhausted.
	ibBob := engine.InterceptBefore(RequestInterceptRequest{CallerScope: bobScope})
	if !ibBob.Terminate || ibBob.StatusCode != http.StatusForbidden {
		t.Fatalf("exhausted user not rejected in InterceptBefore: %+v", ibBob)
	}

	// 3. Alice's single key passes InterceptBefore.
	ibAlice := engine.InterceptBefore(RequestInterceptRequest{CallerScope: aliceScope})
	if ibAlice.Terminate {
		t.Fatalf("eligible user terminated unexpectedly: %+v", ibAlice)
	}

	// 4. Alice requests Codex model when both codex-a and codex-b are available -> picks ONLY codex-a.
	pickCodex := engine.Pick(SchedulerPickRequest{
		Provider: "codex",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": aliceScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "codex-b.json", Provider: "codex", Priority: 10},
			{ID: "codex-a.json", Provider: "codex", Priority: 1},
		},
	})
	if !pickCodex.Handled || pickCodex.Reject || pickCodex.AuthID != "codex-a.json" {
		t.Fatalf("alice codex pick = %+v, want codex-a.json", pickCodex)
	}

	// 5. Alice requests Claude model -> picks ONLY claude-1.json, never claude-2.json!
	pickClaude := engine.Pick(SchedulerPickRequest{
		Provider: "claude",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": aliceScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "claude-2.json", Provider: "claude"},
			{ID: "claude-1.json", Provider: "claude"},
		},
	})
	if !pickClaude.Handled || pickClaude.Reject || pickClaude.AuthID != "claude-1.json" {
		t.Fatalf("alice claude pick = %+v, want claude-1.json", pickClaude)
	}

	// 6. Strict isolation: ONLY codex-b available -> REJECT, never leaks!
	pickIsolated := engine.Pick(SchedulerPickRequest{
		Provider: "codex",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": aliceScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "codex-b.json", Provider: "codex"},
		},
	})
	if !pickIsolated.Handled || !pickIsolated.Reject || pickIsolated.RejectCode != "auth_unavailable" {
		t.Fatalf("expected strict isolation reject, got %+v", pickIsolated)
	}

	// 7. Mixed candidates across codex + claude + openrouter + other -> excludes codex-b and other-key-1.
	pickMixed := engine.Pick(SchedulerPickRequest{
		Providers: []string{"codex", "claude", "openai-compatible-openrouter", "openai-compatible-other"},
		Options:   SchedulerOptions{Metadata: map[string]any{"caller_scope": aliceScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "codex-a.json", Provider: "codex"},
			{ID: "codex-b.json", Provider: "codex"},
			{ID: "claude-1.json", Provider: "claude"},
			{ID: "or-key-1", Provider: "openai-compatible-openrouter", Attributes: map[string]string{"compat_name": "openrouter"}},
			{ID: "other-key-1", Provider: "openai-compatible-other", Attributes: map[string]string{"compat_name": "other"}},
		},
	})
	if !pickMixed.Handled || pickMixed.Reject || pickMixed.DelegateBuiltin != "round-robin" {
		t.Fatalf("expected round-robin delegate for mixed eligible targets, got %+v", pickMixed)
	}
	if !slices.Contains(pickMixed.ExcludeCandidates, "codex-b.json") || !slices.Contains(pickMixed.ExcludeCandidates, "other-key-1") || len(pickMixed.ExcludeCandidates) != 2 {
		t.Fatalf("unexpected excluded candidates: %v", pickMixed.ExcludeCandidates)
	}
}

func TestRouterEnginePullSyncETagAndManagementPush(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Router-Token") != "secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls++
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_ = json.NewEncoder(w).Encode(RouterRulesSnapshot{
			Version:             1,
			DefaultAllowUnbound: false,
			Keys: map[string]RouterKeyRule{
				computeCallerScope("sk-pull-1"): {
					UserID:   1,
					Username: "alice",
					Targets: []RouterRuleTarget{{
						PlanID:       1,
						ResourceKey:  "provider:openai-compatible-x",
						ResourceKind: "provider",
						Provider:     "openai-compatible-x",
						CompatName:   "x",
						RemainingUSD: 5,
					}},
				},
			},
		})
	}))
	defer srv.Close()

	engine := NewRouterEngine()
	defer engine.Stop()
	cfg := parsePluginConfigYAML([]byte("enabled: true\nrules_url: " + srv.URL + "\nsync_token: \"secret-token\"\npoll_interval_seconds: 30\n"))
	engine.cfg.Store(&cfg)

	if err := engine.PullOnce(context.Background()); err != nil {
		t.Fatalf("first pull failed: %v", err)
	}
	if err := engine.PullOnce(context.Background()); err != nil {
		t.Fatalf("second conditional pull failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 HTTP calls, got %d", calls)
	}

	pushBody, _ := json.Marshal(RouterRulesSnapshot{
		Version:             9,
		DefaultAllowUnbound: false,
		Keys:                map[string]RouterKeyRule{},
	})
	resp := engine.HandleManagement(ManagementRequest{
		Method:  http.MethodPost,
		Path:    "/plugins/cpa-pool-router/sync",
		Headers: map[string][]string{"X-Router-Token": {"secret-token"}},
		Body:    pushBody,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("management sync status = %d, body=%s", resp.StatusCode, string(resp.Body))
	}
	statusResp := engine.HandleManagement(ManagementRequest{
		Method: http.MethodGet,
		Path:   "/plugins/cpa-pool-router/status",
	})
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("status endpoint = %d", statusResp.StatusCode)
	}
	var st map[string]any
	if err := json.Unmarshal(statusResp.Body, &st); err != nil {
		t.Fatal(err)
	}
	if st["rules_version"] != float64(9) || st["plugin"] != "cpa-pool-router" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Out-of-order stale push (version 3 < 9) must be ignored.
	staleBody, _ := json.Marshal(RouterRulesSnapshot{
		Version:             3,
		DefaultAllowUnbound: true,
		Keys:                map[string]RouterKeyRule{},
	})
	staleResp := engine.HandleManagement(ManagementRequest{
		Method:  http.MethodPost,
		Path:    "/plugins/cpa-pool-router/sync",
		Headers: map[string][]string{"X-Router-Token": {"secret-token"}},
		Body:    staleBody,
	})
	if staleResp.StatusCode != http.StatusOK {
		t.Fatalf("stale sync status = %d", staleResp.StatusCode)
	}
	var staleOut map[string]any
	if err := json.Unmarshal(staleResp.Body, &staleOut); err != nil {
		t.Fatal(err)
	}
	if staleOut["ignored_stale"] != true || staleOut["rules_version"] != float64(9) {
		t.Fatalf("expected stale push ignored and version 9 kept, got %+v", staleOut)
	}
}

func TestRouterEngineRemoteDefaultAllowUnboundOverridesLocalConfig(t *testing.T) {
	engine := NewRouterEngine()
	defer engine.Stop()
	cfg := parsePluginConfigYAML([]byte("enabled: true\ndefault_allow_unbound: true\n"))
	engine.cfg.Store(&cfg)

	unboundScope := computeCallerScope("sk-unbound")
	if resp := engine.InterceptBefore(RequestInterceptRequest{CallerScope: unboundScope}); resp.Terminate {
		t.Fatalf("expected local default_allow_unbound=true before first sync, got %+v", resp)
	}

	engine.ApplySnapshot(RouterRulesSnapshot{
		Version:             2,
		DefaultAllowUnbound: false,
		Keys:                map[string]RouterKeyRule{},
	}, `"v2"`)
	if resp := engine.InterceptBefore(RequestInterceptRequest{CallerScope: unboundScope}); !resp.Terminate || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected synced default_allow_unbound=false to reject unbound key, got %+v", resp)
	}
}

func TestRouterEngineScopedProviderSharedFileMetadataStatusAndHeaderDeterminism(t *testing.T) {
	engine := NewRouterEngine()
	defer engine.Stop()

	userScope := computeCallerScope("sk-strict-user")
	engine.ApplySnapshot(RouterRulesSnapshot{
		Version:             10,
		DefaultAllowUnbound: false,
		Keys: map[string]RouterKeyRule{
			userScope: {
				UserID:   1,
				Username: "strict",
				Targets: []RouterRuleTarget{
					{
						PlanID:       1,
						ResourceKey:  "provider:gemini-api-key:gem-a",
						ResourceKind: "provider",
						Provider:     "gemini",
						AuthIndex:    "gem-a",
						RemainingUSD: 10,
					},
					{
						PlanID:         2,
						ResourceKey:    "cred:codex:idx-a",
						ResourceKind:   "credential",
						Provider:       "codex",
						CredentialID:   "shared.json",
						CredentialName: "shared.json",
						AuthIndex:      "idx-a",
						RemainingUSD:   10,
					},
					{
						PlanID:         3,
						ResourceKey:    "cred:claude:idx-cl-a",
						ResourceKind:   "credential",
						Provider:       "claude",
						CredentialID:   "virtual-cl-a",
						CredentialName: "claude-shared.json",
						AuthIndex:      "idx-cl-a",
						RemainingUSD:   10,
					},
				},
			},
		},
	}, `"v10"`)

	// 1. Scoped API-key provider (auth_index=gem-a) must NOT wildcard-allow gem-b or OAuth gemini!
	pickGem := engine.Pick(SchedulerPickRequest{
		Provider: "gemini",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": userScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "gem-b-id", Provider: "gemini", Attributes: map[string]string{"auth_index": "gem-b"}},
			{ID: "gem-oauth", Provider: "gemini", Attributes: map[string]string{"file_name": "other.json"}},
			{ID: "gem-a-id", Provider: "gemini", Metadata: map[string]any{"auth_index": "gem-a"}},
		},
	})
	if !pickGem.Handled || pickGem.Reject || pickGem.AuthID != "gem-a-id" {
		t.Fatalf("scoped gemini provider leaked or missed Metadata auth_index: %+v", pickGem)
	}

	// 2. Shared file credential: idx-b sharing shared.json MUST be rejected, never leaked by file_name!
	pickSharedLeak := engine.Pick(SchedulerPickRequest{
		Provider: "codex",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": userScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "shared.json", Provider: "codex", Attributes: map[string]string{"file_name": "shared.json", "auth_index": "idx-b"}},
		},
	})
	if !pickSharedLeak.Handled || !pickSharedLeak.Reject || pickSharedLeak.RejectCode != "auth_unavailable" {
		t.Fatalf("shared.json leaked sibling auth_index idx-b: %+v", pickSharedLeak)
	}

	// 3. Virtual ID shared file: candidate without auth_index but with same file_name must NOT match.
	pickVirtualLeak := engine.Pick(SchedulerPickRequest{
		Provider: "claude",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": userScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "virtual-cl-b", Provider: "claude", Attributes: map[string]string{"file_name": "claude-shared.json"}},
		},
	})
	if !pickVirtualLeak.Handled || !pickVirtualLeak.Reject || pickVirtualLeak.RejectCode != "auth_unavailable" {
		t.Fatalf("virtual shared file leaked sibling candidate: %+v", pickVirtualLeak)
	}

	// 4. A disabled candidate must NOT be picked even if it is the sole matching ID.
	pickDisabled := engine.Pick(SchedulerPickRequest{
		Provider: "codex",
		Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": userScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "shared.json", Provider: "codex", Status: "disabled", Attributes: map[string]string{"auth_index": "idx-a"}},
		},
	})
	if !pickDisabled.Handled || !pickDisabled.Reject || pickDisabled.RejectCode != "auth_unavailable" {
		t.Fatalf("disabled candidate was selected: %+v", pickDisabled)
	}

	// 4b. CPA keeps status "error" after a failed call until the next success and
	// still offers the auth once its cooldown ends. The router must pick it, or a
	// single-credential plan stays rejected forever.
	for _, status := range []string{"error", "cooldown", "unavailable", "refreshing", "pending", ""} {
		pick := engine.Pick(SchedulerPickRequest{
			Provider: "codex",
			Options:  SchedulerOptions{Metadata: map[string]any{"caller_scope": userScope}},
			Candidates: []SchedulerAuthCandidate{
				{ID: "shared.json", Provider: "codex", Status: status, Attributes: map[string]string{"auth_index": "idx-a"}},
			},
		})
		if !pick.Handled || pick.Reject || pick.AuthID != "shared.json" {
			t.Fatalf("candidate offered by CPA with status %q was rejected: %+v", status, pick)
		}
	}

	// 5. Deterministic header fallback precedence (Authorization beats X-Api-Key across repeated runs).
	wantScope := computeCallerScope("sk-auth-primary")
	headers := map[string][]string{
		"X-Api-Key":      {"sk-secondary"},
		"X-Goog-Api-Key": {"sk-tertiary"},
		"Authorization":  {"", "Bearer sk-auth-primary"},
	}
	for i := 0; i < 50; i++ {
		if got := resolveCallerScope("", nil, headers); got != wantScope {
			t.Fatalf("non-deterministic header scope on iter %d: got %q want %q", i, got, wantScope)
		}
	}
}

func TestRouterEngineSyncWarmupAndPushETag(t *testing.T) {
	userScope := computeCallerScope("sk-warmup-user")
	var lastIfNoneMatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastIfNoneMatch = r.Header.Get("If-None-Match")
		if lastIfNoneMatch == `"v2-pushed"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1-warm"`)
		_ = json.NewEncoder(w).Encode(RouterRulesSnapshot{
			Version:             1,
			DefaultAllowUnbound: false,
			Keys: map[string]RouterKeyRule{
				userScope: {
					UserID:   1,
					Username: "warm",
					Targets: []RouterRuleTarget{{
						PlanID:       1,
						ResourceKind: "provider",
						Provider:     "openai-compatible-demo",
						CompatName:   "demo",
						RemainingUSD: 5,
					}},
				},
			},
		})
	}))
	defer srv.Close()

	engine := NewRouterEngine()
	defer engine.Stop()
	engine.Configure(PluginConfig{
		Enabled:             true,
		RulesURL:            srv.URL,
		SyncToken:           "tok",
		PollIntervalSeconds: 60,
		DefaultAllowUnbound: false,
	})

	// Immediately after Configure() returns (no sleep), bound user must NOT be rejected.
	if resp := engine.InterceptBefore(RequestInterceptRequest{CallerScope: userScope}); resp.Terminate {
		t.Fatalf("cold-start warmup did not load rules before Configure returned: %+v", resp)
	}

	// Push v2 with X-Router-ETag -> next PullOnce must send that ETag and receive 304.
	pushBody, _ := json.Marshal(RouterRulesSnapshot{
		Version:             2,
		DefaultAllowUnbound: false,
		Keys:                map[string]RouterKeyRule{userScope: {UserID: 1, Username: "warm", Targets: []RouterRuleTarget{}}},
	})
	pushResp := engine.HandleManagement(ManagementRequest{
		Method:  http.MethodPost,
		Path:    "/plugins/cpa-pool-router/sync",
		Headers: map[string][]string{"X-Router-Token": {"tok"}, "X-Router-ETag": {`"v2-pushed"`}},
		Body:    pushBody,
	})
	if pushResp.StatusCode != http.StatusOK {
		t.Fatalf("push status=%d body=%s", pushResp.StatusCode, string(pushResp.Body))
	}
	if err := engine.PullOnce(context.Background()); err != nil {
		t.Fatalf("PullOnce after push: %v", err)
	}
	if lastIfNoneMatch != `"v2-pushed"` {
		t.Fatalf("PullOnce sent stale If-None-Match=%q, want %q", lastIfNoneMatch, `"v2-pushed"`)
	}
}

func BenchmarkRouterEngineHotPath(b *testing.B) {
	engine := NewRouterEngine()
	defer engine.Stop()
	aliceScope := computeCallerScope("sk-bench-alice")
	engine.ApplySnapshot(RouterRulesSnapshot{
		Version:             1,
		DefaultAllowUnbound: false,
		Keys: map[string]RouterKeyRule{
			aliceScope: {
				UserID:   1,
				Username: "alice",
				Targets: []RouterRuleTarget{
					{PlanID: 1, ResourceKey: "cred:codex:idx-a", ResourceKind: "credential", Provider: "codex", CredentialID: "codex-a.json", AuthIndex: "idx-a", RemainingUSD: 20},
					{PlanID: 2, ResourceKey: "provider:openai-compatible-openrouter", ResourceKind: "provider", Provider: "openai-compatible-openrouter", CompatName: "openrouter", RemainingUSD: 15},
				},
			},
		},
	}, `"v1"`)

	ibReq := RequestInterceptRequest{CallerScope: aliceScope}
	pickReq := SchedulerPickRequest{
		Providers: []string{"codex", "openai-compatible-openrouter"},
		Options:   SchedulerOptions{Metadata: map[string]any{"caller_scope": aliceScope}},
		Candidates: []SchedulerAuthCandidate{
			{ID: "codex-a.json", Provider: "codex"},
			{ID: "codex-b.json", Provider: "codex"},
			{ID: "or-1", Provider: "openai-compatible-openrouter"},
			{ID: "other-1", Provider: "openai-compatible-other"},
		},
	}

	b.Run("InterceptBefore_Eligible", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = engine.InterceptBefore(ibReq)
		}
	})
	b.Run("InterceptBefore_RejectUnbound", func(b *testing.B) {
		req := RequestInterceptRequest{CallerScope: "missing-scope"}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = engine.InterceptBefore(req)
		}
	})
	b.Run("Pick_MixedCandidates", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = engine.Pick(pickReq)
		}
	})
}

func TestRouterEnginePlanModelRestrictions(t *testing.T) {
	engine := NewRouterEngine()
	defer engine.Stop()

	scope := computeCallerScope("sk-model-user")
	cred := func(planID int, idx string, models ...string) RouterRuleTarget {
		return RouterRuleTarget{
			PlanID: planID, ResourceKey: "cred:codex:" + idx, ResourceKind: "credential",
			Provider: "codex", CredentialID: idx + ".json", CredentialName: idx + ".json",
			AuthIndex: idx, RemainingUSD: 10, AllowedModels: models,
		}
	}
	apply := func(targets ...RouterRuleTarget) {
		engine.ApplySnapshot(RouterRulesSnapshot{
			Version: time.Now().UnixNano(),
			Keys:    map[string]RouterKeyRule{scope: {UserID: 1, Username: "u", Targets: targets}},
		}, "")
	}
	candidates := []SchedulerAuthCandidate{
		{ID: "a.json", Provider: "codex", Attributes: map[string]string{"auth_index": "a"}},
		{ID: "b.json", Provider: "codex", Attributes: map[string]string{"auth_index": "b"}},
	}
	pick := func(model string) SchedulerPickResponse {
		return engine.Pick(SchedulerPickRequest{
			Provider: "codex", Model: model,
			Options:    SchedulerOptions{Metadata: map[string]any{"caller_scope": scope}},
			Candidates: candidates,
		})
	}
	intercept := func(model string) RequestInterceptResponse {
		return engine.InterceptBefore(RequestInterceptRequest{Model: model, CallerScope: scope})
	}

	// Only a sol-limited plan on credential a.
	apply(cred(1, "a", "gpt-6.2-sol", "claude-opus-*"))
	for _, model := range []string{"gpt-6.2-sol", "GPT-6.2-Sol(high)", "claude-opus-5"} {
		if got := pick(model); got.Reject || got.AuthID != "a.json" {
			t.Fatalf("%s should route to a: %+v", model, got)
		}
		if got := intercept(model); got.Terminate {
			t.Fatalf("%s should pass intercept: %+v", model, got)
		}
	}
	if got := pick("gpt-6.2-astra"); !got.Reject || got.RejectCode != "model_not_allowed" {
		t.Fatalf("astra should be rejected: %+v", got)
	}
	if got := intercept("gpt-6.2-astra"); !got.Terminate || got.StatusCode != http.StatusForbidden ||
		!strings.Contains(string(got.ResponseBody), "model_not_allowed") {
		t.Fatalf("astra should be rejected at intercept: %+v", got)
	}

	// sol-limited plan on a plus an unrestricted plan on b.
	apply(cred(1, "a", "gpt-6.2-sol"), cred(2, "b"))
	if got := pick("gpt-6.2-astra"); got.Reject || got.AuthID != "b.json" {
		t.Fatalf("astra should only use b: %+v", got)
	}
	if got := pick("gpt-6.2-sol"); got.Reject || got.AuthID != "" || len(got.ExcludeCandidates) != 0 {
		t.Fatalf("sol should be allowed on both a and b: %+v", got)
	}

	// Both plans on the same credential: the union of their models is routable.
	apply(cred(1, "a", "gpt-6.2-sol"), cred(2, "a"))
	if got := pick("gpt-6.2-astra"); got.Reject || got.AuthID != "a.json" {
		t.Fatalf("astra should use a through the unrestricted plan: %+v", got)
	}
}
