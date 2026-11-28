package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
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
