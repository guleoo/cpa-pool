package pool_test

import (
	"context"
	"net/http"
	"testing"

	"cpa-pool/backend/internal/pool"
)

func TestDefaultRegistryMultiProviderNormalizationAndRouting(t *testing.T) {
	reg := pool.NewDefaultRegistry()

	// 1. Codex credential
	codexRes := reg.NormalizeCredential(pool.RawAuthFile{
		ID:        "codex-1.json",
		Name:      "codex-1.json",
		AuthIndex: "idx-codex-1",
		Provider:  "codex",
		Account:   "dev@example.com",
		Raw:       map[string]any{"chatgpt_account_id": "acct_123"},
	})
	if codexRes.ResourceKey != "cred:codex:idx-codex-1" || !codexRes.Capabilities.WindowQuota || !codexRes.Capabilities.ResetCredits {
		t.Fatalf("unexpected codex resource: %+v", codexRes)
	}
	if !reg.MatchUsage(codexRes, pool.UsageIdentity{Provider: "openai", AuthIndex: "idx-codex-1"}) {
		t.Fatal("expected codex adapter to match openai provider alias")
	}

	// 2. Claude credential
	claudeRes := reg.NormalizeCredential(pool.RawAuthFile{
		ID:        "claude-1.json",
		Name:      "claude-1.json",
		AuthIndex: "idx-claude-1",
		Provider:  "anthropic",
		Account:   "claude@example.com",
	})
	if claudeRes.Provider != "claude" || !claudeRes.Capabilities.Inspection || claudeRes.Capabilities.ResetCredits {
		t.Fatalf("unexpected claude resource: %+v", claudeRes)
	}
	if !reg.MatchUsage(claudeRes, pool.UsageIdentity{Provider: "claude", AuthName: "claude-1.json"}) {
		t.Fatal("expected claude adapter to match claude auth name")
	}

	// 3. OpenAI-compatible custom provider
	orRes := reg.NormalizeProvider("openai-compatibility", map[string]any{
		"name":     "OpenRouter",
		"base-url": "https://openrouter.ai/api/v1",
		"models":   []any{map[string]any{"name": "deepseek/r1", "alias": "deepseek-r1"}},
	})
	if orRes.ResourceKey != "provider:openai-compatible-openrouter" || orRes.RouteProvider != "openai-compatible-openrouter" {
		t.Fatalf("unexpected openrouter resource: %+v", orRes)
	}
	if !reg.MatchUsage(orRes, pool.UsageIdentity{Provider: "openai-compatibility", AuthName: "openrouter"}) {
		t.Fatal("expected openai-compat adapter to match generic openai-compatibility + auth fallback")
	}
	rt := reg.BuildRouteTarget(orRes, 7, "OR Plan", 12.5)
	if rt.Provider != "openai-compatible-openrouter" || rt.CompatName != "OpenRouter" || rt.ResourceKey != orRes.ResourceKey {
		t.Fatalf("unexpected route target: %+v", rt)
	}

	// 4. Unknown future provider automatically handled by GenericAdapter
	futureRes := reg.NormalizeCredential(pool.RawAuthFile{
		ID:        "future-1.json",
		Name:      "future-1.json",
		AuthIndex: "idx-future-1",
		Provider:  "deepseek-oauth",
		Account:   "ds@example.com",
	})
	if futureRes.ResourceKey != "cred:deepseek-oauth:idx-future-1" || futureRes.Capabilities.WindowQuota {
		t.Fatalf("unexpected generic resource: %+v", futureRes)
	}
	if !reg.MatchUsage(futureRes, pool.UsageIdentity{Provider: "deepseek-oauth", AuthIndex: "idx-future-1"}) {
		t.Fatal("expected generic adapter to match usage")
	}
}

func TestCodexAndClaudeWindowObservationAndResetWithFakeGateway(t *testing.T) {
	reg := pool.NewDefaultRegistry()
	gw := pool.NewFakeCPAGateway()
	gw.ProxyAPICallFn = func(_ context.Context, req pool.ProxyAPICallRequest) (pool.ProxyAPICallResponse, error) {
		switch req.URL {
		case "https://chatgpt.com/backend-api/wham/usage":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"rate_limit":{"primary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_at":1795800000},"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_at":1796300000}}}`),
			}, nil
		case "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"status":"reset_applied"}`),
			}, nil
		case "https://api.anthropic.com/api/oauth/usage":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"five_hour":{"utilization":40,"resets_at":"2026-11-28T16:00:00Z"},"seven_day":{"utilization":15,"resets_at":"2026-12-04T00:00:00Z"}}`),
			}, nil
		default:
			return pool.ProxyAPICallResponse{StatusCode: http.StatusNotFound}, nil
		}
	}

	codexRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-c1", Provider: "codex", Name: "c1.json"})
	wins, err := reg.ObserveWindows(context.Background(), gw, codexRes)
	if err != nil || len(wins) != 2 {
		t.Fatalf("codex ObserveWindows: len=%d err=%v", len(wins), err)
	}
	if wins[0].WindowKey != pool.Window5h || wins[0].RemainingPercent != 65 || wins[1].WindowKey != pool.WindowWeekly || wins[1].RemainingPercent != 80 {
		t.Fatalf("unexpected codex windows: %+v", wins)
	}

	resetRes, err := reg.ResetQuota(context.Background(), gw, codexRes, nil)
	if err != nil || !resetRes.Success {
		t.Fatalf("codex ResetQuota: %+v err=%v", resetRes, err)
	}
	if len(gw.CooldownCleared) != 1 || gw.CooldownCleared[0] != "idx-c1" {
		t.Fatalf("expected ClearRoutingCooldown called for idx-c1, got %v", gw.CooldownCleared)
	}

	claudeRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-cl1", Provider: "claude", Name: "cl1.json"})
	clWins, err := reg.ObserveWindows(context.Background(), gw, claudeRes)
	if err != nil || len(clWins) != 2 {
		t.Fatalf("claude ObserveWindows: len=%d err=%v", len(clWins), err)
	}
	if clWins[0].WindowKey != pool.Window5h || clWins[0].RemainingPercent != 60 || clWins[1].WindowKey != pool.WindowWeekly || clWins[1].RemainingPercent != 85 {
		t.Fatalf("unexpected claude windows: %+v", clWins)
	}
}
