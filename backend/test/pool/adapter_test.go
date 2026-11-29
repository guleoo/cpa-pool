package pool_test

import (
	"context"
	"encoding/json"
	"errors"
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

func TestAllCredentialProvidersObserveQuotaViaGateway(t *testing.T) {
	reg := pool.NewDefaultRegistry()
	gw := pool.NewFakeCPAGateway()
	gw.AuthPayloads["codex-dl.json"] = []byte(`{"account_id":"acct-from-download"}`)
	gw.AuthPayloads["meta-1.json"] = []byte(`{"dca_token":"meta-secret-token"}`)
	gw.AuthPayloads["ag-1.json"] = []byte(`{"project_id":"proj-from-download"}`)

	seenHeaders := map[string]map[string]string{}
	gw.ProxyAPICallFn = func(_ context.Context, req pool.ProxyAPICallRequest) (pool.ProxyAPICallResponse, error) {
		seenHeaders[req.URL] = req.Headers
		switch req.URL {
		case "https://chatgpt.com/backend-api/wham/usage":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body: []byte(`{
					"rate_limit":{
						"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_at":1795800000},
						"secondary_window":{"used_percent":40,"limit_window_seconds":604800,"reset_at":1796300000}
					},
					"additional_rate_limits":[{"metered_feature":"codex_spark","rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_at":1795800000}}}]
				}`),
			}, nil
		case "https://api.anthropic.com/api/oauth/usage":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body: []byte(`{
					"five_hour":{"utilization":30,"resets_at":"2026-11-28T16:00:00Z"},
					"seven_day":{"utilization":20,"resets_at":"2026-12-04T00:00:00Z"},
					"seven_day_sonnet":{"utilization":15,"resets_at":"2026-12-04T00:00:00Z"}
				}`),
			}, nil
		case "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary":
			var body map[string]string
			_ = json.Unmarshal([]byte(req.Data), &body)
			if body["project"] != "proj-from-download" {
				t.Errorf("antigravity project=%q, want proj-from-download", body["project"])
			}
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"buckets":[{"modelId":"gemini-2.5-pro","remainingFraction":0.75,"resetTime":"2026-11-29T18:00:00Z"}]}`),
			}, nil
		case "https://api.kimi.com/coding/v1/usages":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"limits":[{"scope":"daily","window":{"duration":1440,"timeUnit":"MINUTE"},"detail":{"limit":100,"remaining":60,"resetTime":"2026-11-30T00:00:00Z"}}]}`),
			}, nil
		case "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"userStatus":{"planStatus":{"dailyQuotaRemainingPercent":55,"dailyQuotaResetAtUnix":1796000000,"weeklyQuotaRemainingPercent":80,"weeklyQuotaResetAtUnix":1796500000}}}`),
			}, nil
		case "https://api.meta.ai/muse-code/key":
			if req.Headers["Authorization"] != "Bearer meta-secret-token" {
				t.Errorf("meta auth header=%q", req.Headers["Authorization"])
			}
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"quota":{"remaining_percent":62.5,"window":"24h","reset_at":"2026-11-30T00:00:00Z"}}`),
			}, nil
		case "https://cli-chat-proxy.grok.com/v1/billing?format=credits":
			return pool.ProxyAPICallResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"config":{"creditUsagePercent":35,"limit_window_seconds":86400,"reset_at":1796000000}}`),
			}, nil
		default:
			return pool.ProxyAPICallResponse{StatusCode: http.StatusNotFound}, nil
		}
	}

	ctx := context.Background()

	// 1. Codex (downloads account_id fallback + parses main & spark windows)
	codexRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-codex", Name: "codex-dl.json", Provider: "codex"})
	codexObs, err := reg.ObserveQuota(ctx, gw, codexRes)
	if err != nil || len(codexObs.Windows) != 3 {
		t.Fatalf("codex obs=%+v err=%v", codexObs, err)
	}
	if seenHeaders["https://chatgpt.com/backend-api/wham/usage"]["Chatgpt-Account-Id"] != "acct-from-download" {
		t.Fatalf("codex header missing downloaded account_id: %+v", seenHeaders["https://chatgpt.com/backend-api/wham/usage"])
	}
	if codexObs.Windows[2].WindowKey != "spark:5h" || codexObs.Windows[2].RemainingPercent != 90 {
		t.Fatalf("codex spark window=%+v", codexObs.Windows[2])
	}

	// 2. Claude (main + sonnet family window)
	claudeRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-claude", Name: "claude.json", Provider: "claude"})
	claudeObs, err := reg.ObserveQuota(ctx, gw, claudeRes)
	if err != nil || len(claudeObs.Windows) != 3 || claudeObs.Windows[2].WindowKey != "weekly:sonnet" {
		t.Fatalf("claude obs=%+v err=%v", claudeObs, err)
	}

	// 3. Antigravity (downloads project_id fallback)
	agRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-ag", Name: "ag-1.json", Provider: "antigravity"})
	agObs, err := reg.ObserveQuota(ctx, gw, agRes)
	if err != nil || len(agObs.Windows) != 1 || agObs.Windows[0].RemainingPercent != 75 || agObs.Windows[0].CycleStartMS <= 0 {
		t.Fatalf("antigravity obs=%+v err=%v", agObs, err)
	}

	// 4. Kimi
	kimiRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-kimi", Name: "kimi.json", Provider: "kimi"})
	kimiObs, err := reg.ObserveQuota(ctx, gw, kimiRes)
	if err != nil || len(kimiObs.Windows) != 1 || kimiObs.Windows[0].WindowKey != pool.WindowDaily || kimiObs.Windows[0].RemainingPercent != 60 || kimiObs.Windows[0].CycleStartMS <= 0 {
		t.Fatalf("kimi obs=%+v err=%v", kimiObs, err)
	}

	// 5. Devin
	devinRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-devin", Name: "devin.json", Provider: "devin"})
	if !devinRes.Capabilities.WindowQuota || !devinRes.Capabilities.Inspection {
		t.Fatalf("devin capabilities=%+v", devinRes.Capabilities)
	}
	devinObs, err := reg.ObserveQuota(ctx, gw, devinRes)
	if err != nil || len(devinObs.Windows) != 2 || devinObs.Windows[0].WindowKey != pool.WindowDaily || devinObs.Windows[0].RemainingPercent != 55 || devinObs.Windows[1].WindowKey != pool.WindowWeekly || devinObs.Windows[1].RemainingPercent != 80 {
		t.Fatalf("devin obs=%+v err=%v", devinObs, err)
	}

	// 6. Meta (fetches dca_token from DownloadAuthFile, never stored in Metadata)
	metaRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-meta", Name: "meta-1.json", Provider: "meta", Raw: map[string]any{"dca_token": "should-not-persist"}})
	if _, leaked := metaRes.Metadata["dca_token"]; leaked {
		t.Fatal("dca_token must not be persisted into PoolResource.Metadata")
	}
	if !metaRes.Capabilities.WindowQuota {
		t.Fatalf("meta capabilities=%+v", metaRes.Capabilities)
	}
	metaObs, err := reg.ObserveQuota(ctx, gw, metaRes)
	if err != nil || len(metaObs.Windows) != 1 || metaObs.Windows[0].WindowKey != pool.WindowDaily || metaObs.Windows[0].RemainingPercent != 62.5 {
		t.Fatalf("meta obs=%+v err=%v", metaObs, err)
	}

	// 7. xAI / Grok
	xaiRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-xai", Name: "grok.json", Provider: "grok"})
	if xaiRes.Provider != "xai" || !xaiRes.Capabilities.WindowQuota {
		t.Fatalf("xai res=%+v", xaiRes)
	}
	xaiObs, err := reg.ObserveQuota(ctx, gw, xaiRes)
	if err != nil || len(xaiObs.Windows) != 1 || xaiObs.Windows[0].WindowKey != pool.WindowDaily || xaiObs.Windows[0].RemainingPercent != 65 {
		t.Fatalf("xai obs=%+v err=%v", xaiObs, err)
	}

	// 8. Unknown provider without plugin quota -> ErrQuotaUnsupported from ObserveQuota, nil from ObserveWindows
	unknownRes := reg.NormalizeCredential(pool.RawAuthFile{AuthIndex: "idx-unk", Name: "unk.json", Provider: "future-oauth"})
	if _, err := reg.ObserveQuota(ctx, gw, unknownRes); !errors.Is(err, pool.ErrQuotaUnsupported) {
		t.Fatalf("expected ErrQuotaUnsupported for unknown provider, got %v", err)
	}
	if wins, err := reg.ObserveWindows(ctx, gw, unknownRes); err != nil || len(wins) != 0 {
		t.Fatalf("ObserveWindows unknown: wins=%+v err=%v", wins, err)
	}

	// 9. CPA plugin pass-through works even for unknown future provider
	gw.PluginQuotaFn = func(_ context.Context, authIndex, _ string) ([]byte, bool, error) {
		if authIndex == "idx-unk" {
			return []byte(`{"groups":[{"display_name":"default","buckets":[{"window":"5h","remaining_fraction":0.8,"reset_time":"2026-11-29T18:00:00Z"}]}]}`), true, nil
		}
		return nil, false, nil
	}
	pluginObs, err := reg.ObserveQuota(ctx, gw, unknownRes)
	if err != nil || pluginObs.Source != "plugin" || len(pluginObs.Windows) != 1 || pluginObs.Windows[0].RemainingPercent != 80 {
		t.Fatalf("plugin obs=%+v err=%v", pluginObs, err)
	}
}

func TestAPIKeyProviderRouteTargetAndUsageMatchPreserveProviderKind(t *testing.T) {
	reg := pool.NewDefaultRegistry()
	for _, tc := range []struct {
		section  string
		wantProv string
	}{
		{"claude-api-key", "claude"},
		{"codex-api-key", "codex"},
		{"xai-api-key", "xai"},
		{"meta-api-key", "meta"},
		{"gemini-api-key", "gemini"},
	} {
		res := reg.NormalizeProvider(tc.section, map[string]any{
			"api-key":    "sk-provider-secret",
			"base-url":   "https://api.example.com",
			"auth-index": "idx-" + tc.wantProv,
		})
		if res.Kind != pool.KindProvider || res.Provider != tc.wantProv {
			t.Fatalf("%s normalize=%+v", tc.section, res)
		}
		rt := reg.BuildRouteTarget(res, 1, "Plan", 10)
		if rt.ResourceKind != pool.KindProvider || rt.Provider != tc.wantProv || rt.AuthIndex != "idx-"+tc.wantProv {
			t.Fatalf("%s BuildRouteTarget=%+v, want ResourceKind=provider", tc.section, rt)
		}
		if !reg.MatchUsage(res, pool.UsageIdentity{Provider: tc.wantProv, AuthIndex: "idx-" + tc.wantProv}) {
			t.Fatalf("%s MatchUsage failed for exact auth_index", tc.section)
		}
		if reg.MatchUsage(res, pool.UsageIdentity{Provider: tc.wantProv, AuthIndex: "other-idx"}) {
			t.Fatalf("%s MatchUsage falsely matched different auth_index", tc.section)
		}

		// Also verify API-key provider without auth_index preserves KindProvider and matches provider usage.
		unscoped := reg.NormalizeProvider(tc.section, map[string]any{
			"api-key":  "sk-unscoped",
			"base-url": "https://api.example.com",
		})
		unscopedRT := reg.BuildRouteTarget(unscoped, 2, "Unscoped", 5)
		if unscopedRT.ResourceKind != pool.KindProvider || unscopedRT.Provider != tc.wantProv || unscopedRT.AuthIndex != "" {
			t.Fatalf("%s unscoped BuildRouteTarget=%+v", tc.section, unscopedRT)
		}
		if !reg.MatchUsage(unscoped, pool.UsageIdentity{Provider: tc.wantProv}) {
			t.Fatalf("%s unscoped MatchUsage failed", tc.section)
		}
	}
}
