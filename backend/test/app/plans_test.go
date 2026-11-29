package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cpa-pool/backend/internal/pool"
)

func seedQuotaTestUser(t *testing.T, a *App, username string) int {
	t.Helper()
	now := dbTime(time.Now())
	salt, err := createSalt()
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.db.Exec(`
		INSERT INTO users (username, password_hash, password_salt, is_admin, nickname, created_at, updated_at)
		VALUES (?, ?, ?, 0, ?, ?, ?)
	`, username, hashPassword("password123", salt), salt, username, now, now)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return int(id)
}

func seedQuotaTestPrice(t *testing.T, a *App, provider, model string, inputUSDPerMillion float64) {
	t.Helper()
	_, err := a.db.Exec(`
		INSERT INTO model_prices (
			provider, model, input_usd_per_million, output_usd_per_million,
			cache_read_usd_per_million, cache_creation_usd_per_million,
			source, auto_synced, updated_at
		) VALUES (?, ?, ?, 0, 0, 0, 'manual', 0, ?)
		ON CONFLICT(provider, model) DO UPDATE SET input_usd_per_million = excluded.input_usd_per_million
	`, provider, model, inputUSDPerMillion, dbTime(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
}

func seedQuotaTestAPIKey(t *testing.T, a *App, userID int, apiKey string) {
	t.Helper()
	now := dbTime(time.Now())
	_, err := a.db.Exec(`
		INSERT INTO user_api_keys (api_key_hash, user_id, api_key, description, created_at, updated_at)
		VALUES (?, ?, ?, 'VSCode', ?, ?)
	`, hashAPIKey(apiKey), userID, apiKey, now, now)
	if err != nil {
		t.Fatal(err)
	}
}

func seedTestCodexResource(t *testing.T, a *App, authIndex, credName, account string) string {
	t.Helper()
	res := a.adapters().NormalizeCredential(pool.RawAuthFile{
		ID:        credName,
		Name:      credName,
		AuthIndex: authIndex,
		Provider:  "codex",
		Account:   account,
	})
	if err := a.ensurePoolResourceExists(context.Background(), res); err != nil {
		t.Fatal(err)
	}
	return res.ResourceKey
}

func seedTestOpenAICompatResource(t *testing.T, a *App, name string) string {
	t.Helper()
	res := a.adapters().NormalizeProvider("openai-compatibility", map[string]any{
		"name":     name,
		"base-url": "https://api.example.com/v1",
	})
	if err := a.ensurePoolResourceExists(context.Background(), res); err != nil {
		t.Fatal(err)
	}
	return res.ResourceKey
}

func TestPlanValidationAndCouplingRules(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	u1 := seedQuotaTestUser(t, a, "alice")
	u2 := seedQuotaTestUser(t, a, "bob")

	codexKey := seedTestCodexResource(t, a, "idx-1", "codex-a.json", "a@example.com")
	orKey := seedTestOpenAICompatResource(t, a, "OpenRouter")

	// 1. Codex monthly window CANNOT use follow_resource.
	enabled := true
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "invalid-monthly-follow",
		Name:                 "Invalid Monthly Follow",
		Enabled:              &enabled,
		ResourceKey:          codexKey,
		ResourceSharePercent: 50,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindowMonthly,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		Members:              []planMemberInput{{UserID: u1, SharePercent: 50}},
	}); err == nil {
		t.Fatal("expected error for codex monthly + follow_resource")
	}

	// 2. Window forecast plan requires baseline_usd > 0.
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "missing-baseline",
		Name:                 "Missing Baseline",
		Enabled:              &enabled,
		ResourceKey:          codexKey,
		ResourceSharePercent: 50,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindow5h,
		BaselineUSD:          0,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		Members:              []planMemberInput{{UserID: u1, SharePercent: 50}},
	}); err == nil {
		t.Fatal("expected error for baseline_usd == 0")
	}

	// 3. Valid Codex 5h plan with 98% share (no protection threshold needed) -> baseline fallback.
	p1, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "codex-5h-main",
		Name:                 "Codex 5h Main",
		Enabled:              &enabled,
		ResourceKey:          codexKey,
		ResourceSharePercent: 98,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindow5h,
		BaselineUSD:          20,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		ToleranceUSD:         1.0,
		Members: []planMemberInput{
			{UserID: u1, SharePercent: 60},
			{UserID: u2, SharePercent: 40},
		},
	})
	if err != nil {
		t.Fatalf("createPlan p1: %v", err)
	}
	if math.Abs(p1.EffectivePoolUSD-19.6) > 0.01 {
		t.Fatalf("p1 EffectivePoolUSD = %.4f, want 19.6", p1.EffectivePoolUSD)
	}
	if p1.PoolBasis != "baseline" {
		t.Fatalf("p1 PoolBasis = %q, want baseline", p1.PoolBasis)
	}
	if len(p1.Members) != 2 || math.Abs(p1.Members[0].AllocatedUSD-11.76) > 0.01 || math.Abs(p1.Members[1].AllocatedUSD-7.84) > 0.01 {
		t.Fatalf("unexpected member allocations: %+v", p1.Members)
	}

	// 4. Exceeding 100% total credential share across enabled plans on same resource must fail.
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "codex-overflow",
		Name:                 "Codex Overflow",
		Enabled:              &enabled,
		ResourceKey:          codexKey,
		ResourceSharePercent: 5,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindow5h,
		BaselineUSD:          20,
		CycleMode:            PlanCycleFixedCycle,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 1}},
	}); err == nil {
		t.Fatal("expected error when credential share sum exceeds 100%")
	}

	// 5. Provider plan cannot use follow_resource or window_forecast.
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "invalid-provider-follow",
		Name:                 "Invalid Provider Follow",
		Enabled:              &enabled,
		ResourceKey:          orKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          50,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 25}},
	}); err == nil {
		t.Fatal("expected error for provider + follow_resource")
	}

	// 6. Valid OpenAI-compatible provider plan (fixed balance mode, fixed 7d cycle).
	p2, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "openrouter-backup",
		Name:                 "OpenRouter Backup",
		Enabled:              &enabled,
		ResourceKey:          orKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 10}},
	})
	if err != nil {
		t.Fatalf("createPlan p2: %v", err)
	}
	if p2.ResourceKey != "provider:openai-compatible-openrouter" {
		t.Fatalf("p2 ResourceKey = %q, want provider:openai-compatible-openrouter", p2.ResourceKey)
	}
	if len(p2.Members) != 1 || p2.Members[0].AllocatedUSD != 10 {
		t.Fatalf("p2 members = %+v", p2.Members)
	}
}

func TestPlanDynamicForecastRolloverBillingAndRouterRules(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	u1 := seedQuotaTestUser(t, a, "alice")
	u2 := seedQuotaTestUser(t, a, "bob")
	seedQuotaTestPrice(t, a, "codex", "gpt-5.4", 1.0)
	seedQuotaTestPrice(t, a, "openai-compatible-myx", "deepseek-v3", 1.0)

	codexKey := seedTestCodexResource(t, a, "auth-codex-a", "codex-a.json", "a@example.com")
	myxKey := seedTestOpenAICompatResource(t, a, "myx")

	aliceKey := "sk-alice-universal-key-001"
	bobKey := "sk-bob-universal-key-002"
	nowStr := dbTime(time.Now())
	_, err = a.db.Exec(`INSERT INTO user_api_keys (api_key_hash, user_id, api_key, description, created_at, updated_at) VALUES (?, ?, ?, 'alice key', ?, ?), (?, ?, ?, 'bob key', ?, ?)`,
		hashAPIKey(aliceKey), u1, aliceKey, nowStr, nowStr,
		hashAPIKey(bobKey), u2, bobKey, nowStr, nowStr,
	)
	if err != nil {
		t.Fatal(err)
	}

	enabled := true
	pCodex, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "codex-a-5h",
		Name:                 "Codex-A 5h",
		Enabled:              &enabled,
		ResourceKey:          codexKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindow5h,
		BaselineUSD:          10,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		ToleranceUSD:         1.0,
		Members:              []planMemberInput{{UserID: u1, SharePercent: 50}},
	})
	if err != nil {
		t.Fatal(err)
	}

	pCustom, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "provider-x-weekly",
		Name:                 "Provider-X Weekly",
		Enabled:              &enabled,
		ResourceKey:          myxKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          30,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 3.0}},
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := a.buildRouterRulesSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.DefaultAllowUnbound {
		t.Fatal("expected DefaultAllowUnbound = false")
	}
	aliceScope := cpaCallerScope(aliceKey)
	bobScope := cpaCallerScope(bobKey)
	if len(snap.Keys[aliceScope].Targets) != 2 {
		t.Fatalf("alice targets = %+v, want 2", snap.Keys[aliceScope].Targets)
	}
	if len(snap.Keys[bobScope].Targets) != 0 {
		t.Fatalf("bob targets = %+v, want 0", snap.Keys[bobScope].Targets)
	}

	// Observe Codex 5h window forecast: used 25% with $5 current cost => forecast total = $20!
	reset1 := time.Now().Add(3 * time.Hour).Truncate(time.Second)
	a.observeCredentialWindowForecast(ctx, credentialItem{
		ID:        "codex-a.json",
		Name:      "codex-a.json",
		AuthIndex: "auth-codex-a",
		Provider:  "codex",
		Account:   "a@example.com",
	}, []map[string]any{{
		"provider_window_id": "five_hour",
		"name":               "5h",
		"period_seconds":     planFiveHourPeriodSeconds,
		"remaining_percent":  75.0,
		"reset_at":           apiDateTime(reset1),
		"window_usage": map[string]any{
			"current": map[string]any{
				"estimated_cost_usd": 5.0,
				"from":               apiDateTime(reset1.Add(-5 * time.Hour)),
				"to":                 apiDateTime(reset1),
			},
		},
	}}, time.Now())

	if _, err := a.reconcileAllPlans(ctx, false, "forecast update"); err != nil {
		t.Fatal(err)
	}
	pCodexAfter, err := a.getPlanRow(ctx, pCodex.ID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(pCodexAfter.EffectivePoolUSD-20.0) > 0.01 {
		t.Fatalf("pCodexAfter EffectivePoolUSD = %.2f, want 20.00", pCodexAfter.EffectivePoolUSD)
	}
	if math.Abs(pCodexAfter.Members[0].AllocatedUSD-10.0) > 0.01 {
		t.Fatalf("alice codex allocated = %.2f, want 10.00", pCodexAfter.Members[0].AllocatedUSD)
	}

	// Alice spends $3.00 on Custom Provider X -> exhausted; Codex-A stays active.
	_, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"openai-compatible-myx","model":"deepseek-v3","request_id":"req-x-1","input_tokens":3000000,"total_tokens":3000000}`))
	if err != nil || !created {
		t.Fatalf("saveUsageMessage custom provider failed: created=%v err=%v", created, err)
	}
	pCustomAfter, err := a.getPlanRow(ctx, pCustom.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !pCustomAfter.Members[0].Exhausted || math.Abs(pCustomAfter.Members[0].UsedUSD-3.0) > 0.01 {
		t.Fatalf("expected pCustom exhausted with used=3.0, got %+v", pCustomAfter.Members[0])
	}
	snap2, err := a.buildRouterRulesSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap2.Keys[aliceScope].Targets) != 1 || snap2.Keys[aliceScope].Targets[0].PlanID != pCodex.ID {
		t.Fatalf("expected only Codex plan left in alice targets, got %+v", snap2.Keys[aliceScope].Targets)
	}

	// Alice spends $4.00 on Codex-A, then +10s reset_at jitter must NOT roll over cycle!
	_, _, err = a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"codex","auth_index":"auth-codex-a","model":"gpt-5.4","request_id":"req-c-1","input_tokens":4000000,"total_tokens":4000000}`))
	if err != nil {
		t.Fatal(err)
	}
	a.observeCredentialWindowForecast(ctx, credentialItem{
		ID:        "codex-a.json",
		Name:      "codex-a.json",
		AuthIndex: "auth-codex-a",
		Provider:  "codex",
		Account:   "a@example.com",
	}, []map[string]any{{
		"provider_window_id": "five_hour",
		"name":               "5h",
		"period_seconds":     planFiveHourPeriodSeconds,
		"remaining_percent":  55.0,
		"reset_at":           apiDateTime(reset1.Add(10 * time.Second)),
		"window_usage": map[string]any{
			"current": map[string]any{
				"estimated_cost_usd": 9.0,
				"from":               apiDateTime(reset1.Add(-5 * time.Hour)),
				"to":                 apiDateTime(reset1.Add(10 * time.Second)),
			},
		},
	}}, time.Now())
	if _, err := a.reconcileAllPlans(ctx, false, "jitter check"); err != nil {
		t.Fatal(err)
	}
	pCodexJitter, _ := a.getPlanRow(ctx, pCodex.ID)
	if math.Abs(pCodexJitter.Members[0].UsedUSD-4.0) > 0.01 {
		t.Fatalf("10s reset_at jitter falsely reset used_usd: got %.2f, want 4.00", pCodexJitter.Members[0].UsedUSD)
	}

	// Real 5h window rollover (+5h) -> must reset used_usd back to 0!
	reset2 := reset1.Add(5 * time.Hour)
	a.observeCredentialWindowForecast(ctx, credentialItem{
		ID:        "codex-a.json",
		Name:      "codex-a.json",
		AuthIndex: "auth-codex-a",
		Provider:  "codex",
		Account:   "a@example.com",
	}, []map[string]any{{
		"provider_window_id": "five_hour",
		"name":               "5h",
		"period_seconds":     planFiveHourPeriodSeconds,
		"remaining_percent":  100.0,
		"reset_at":           apiDateTime(reset2),
		"window_usage": map[string]any{
			"current":  map[string]any{"estimated_cost_usd": 0.0},
			"previous": map[string]any{"estimated_cost_usd": 20.0},
		},
	}}, time.Now())
	if _, err := a.reconcileAllPlans(ctx, false, "rollover"); err != nil {
		t.Fatal(err)
	}
	pCodexRolled, _ := a.getPlanRow(ctx, pCodex.ID)
	if pCodexRolled.Members[0].UsedUSD != 0 {
		t.Fatalf("expected used_usd reset to 0 on rollover, got %.2f", pCodexRolled.Members[0].UsedUSD)
	}

	// Verify /api/internal/router-rules auth & ETag 304.
	handler := a.Routes()
	syncSettings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/internal/router-rules", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated router-rules = %d, want 401", unauthRec.Code)
	}
	req1 := httptest.NewRequest(http.MethodGet, "/api/internal/router-rules", nil)
	req1.Header.Set("X-Router-Token", syncSettings.SyncToken)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("router-rules status = %d, body=%s", rec1.Code, rec1.Body.String())
	}
	etag := strings.TrimSpace(rec1.Header().Get("ETag"))
	if etag == "" {
		t.Fatal("expected ETag on router-rules response")
	}
	var decoded RouterRulesSnapshot
	if err := json.Unmarshal(rec1.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Keys[aliceScope].Targets) != 1 {
		t.Fatalf("decoded alice targets = %+v", decoded.Keys[aliceScope].Targets)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/internal/router-rules", nil)
	req2.Header.Set("X-Router-Token", syncSettings.SyncToken)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("conditional router-rules status = %d, want 304", rec2.Code)
	}
}

func TestPlanReviewFixesCoverage(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	ctx := context.Background()
	a, err := NewWithOptions(ctx, NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "test-password", "nickname": "Admin",
	}, nil, nil)
	carolID := seedQuotaTestUser(t, a, "carol")

	now := time.Now().In(appTimeLocation)
	nowStr := dbTime(now)
	carolKey := "sk-carol-review-key"
	seedQuotaTestAPIKey(t, a, carolID, carolKey)
	deepseekKey := seedTestOpenAICompatResource(t, a, "deepseek")
	_, err = a.db.ExecContext(ctx, `
		INSERT INTO model_prices (
			provider, model, input_usd_per_million, output_usd_per_million,
			cache_read_usd_per_million, cache_creation_usd_per_million,
			source, auto_synced, updated_at
		) VALUES ('openai-compatible-deepseek', 'deepseek-r1', 1000.0, 1000.0, 0, 0, 'manual', 0, ?),
		         ('openai-compatibility', 'deepseek-r1', 1000.0, 1000.0, 0, 0, 'manual', 0, ?)
	`, nowStr, nowStr)
	if err != nil {
		t.Fatal(err)
	}

	enabled := true
	pastStart := apiDateTime(now.Add(-48 * time.Hour))
	pastEnd := apiDateTime(now.Add(-2 * time.Hour))
	expiredPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "expired-fixed-cycle",
		Name:                 "Expired Fixed Cycle",
		Enabled:              &enabled,
		ResourceKey:          deepseekKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 86400,
		StartsAt:             &pastStart,
		EndsAt:               &pastEnd,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: carolID, FixedBalanceUSD: 20}},
	})
	if err != nil {
		t.Fatalf("create expiredPlan: %v", err)
	}
	activePlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "active-fixed-cycle",
		Name:                 "Active Fixed Cycle",
		Enabled:              &enabled,
		ResourceKey:          deepseekKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 86400,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: carolID, FixedBalanceUSD: 20}},
	})
	if err != nil {
		t.Fatalf("create activePlan: %v", err)
	}

	raw := fmt.Sprintf(`{"request_id":"req-compat-1","timestamp":%q,"provider":"openai-compatibility","model":"deepseek-r1","auth":"deepseek","api_key":%q,"input_tokens":1000,"output_tokens":1000,"total_tokens":2000}`, now.Format(time.RFC3339), carolKey)
	if _, created, err := a.saveUsageMessage(ctx, []byte(raw)); err != nil || !created {
		t.Fatalf("saveUsageMessage: created=%v err=%v", created, err)
	}
	expRow, _ := a.getPlanRow(ctx, expiredPlan.ID)
	actRow, _ := a.getPlanRow(ctx, activePlan.ID)
	if expRow.Members[0].UsedUSD != 0 {
		t.Fatalf("expired fixed_cycle plan was charged %.4f, want 0", expRow.Members[0].UsedUSD)
	}
	if math.Abs(actRow.Members[0].UsedUSD-2.0) > 0.01 {
		t.Fatalf("active fixed_cycle plan used = %.4f, want 2.00", actRow.Members[0].UsedUSD)
	}

	summary, err := a.currentUserPlansSummary(ctx, carolID)
	if err != nil {
		t.Fatalf("currentUserPlansSummary: %v", err)
	}
	if len(summary.Plans) != 2 || summary.ActivePlanCount != 1 || summary.EligiblePlanCount != 1 {
		t.Fatalf("unexpected user plans summary: %+v", summary)
	}
	if math.Abs(summary.TotalUsedUSD-2.0) > 0.01 || math.Abs(summary.TotalRemainingUSD-18.0) > 0.01 {
		t.Fatalf("unexpected user totals: used=%.2f rem=%.2f", summary.TotalUsedUSD, summary.TotalRemainingUSD)
	}

	var gotAuthHeader, gotRouterToken string
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		gotRouterToken = r.Header.Get("X-Router-Token")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer cpaMock.Close()

	_, err = a.db.ExecContext(ctx, `UPDATE app_settings SET cliaproxy_url = ?, management_key = 'mgmt-secret-123' WHERE id = 1`, cpaMock.URL)
	if err != nil {
		t.Fatal(err)
	}
	a.invalidateConfigCache()
	manualPushURL := cpaMock.URL + "/v0/management/plugins/cpa-pool-router/sync"
	if _, err := a.updateRouterSyncSettings(ctx, routerSyncUpdatePayload{PluginPushURL: &manualPushURL}); err != nil {
		t.Fatalf("updateRouterSyncSettings: %v", err)
	}
	view, err := a.pushRouterRulesNow(ctx)
	if err != nil {
		t.Fatalf("pushRouterRulesNow: %v", err)
	}
	if view.LastPushError != nil {
		t.Fatalf("expected clean push, got error: %s", *view.LastPushError)
	}
	if gotAuthHeader != "Bearer mgmt-secret-123" {
		t.Fatalf("manual management push missing Authorization header: got %q", gotAuthHeader)
	}
	if gotRouterToken != view.SyncToken {
		t.Fatalf("manual management push X-Router-Token = %q, want %q", gotRouterToken, view.SyncToken)
	}

	stateReq1 := httptest.NewRequest(http.MethodGet, "/api/plans/state", nil)
	for _, c := range cookies {
		stateReq1.AddCookie(c)
	}
	stateRec1 := httptest.NewRecorder()
	handler.ServeHTTP(stateRec1, stateReq1)
	if stateRec1.Code != http.StatusOK {
		t.Fatalf("plans/state status = %d, body=%s", stateRec1.Code, stateRec1.Body.String())
	}
	stateETag := stateRec1.Header().Get("ETag")
	if stateETag == "" {
		t.Fatal("expected ETag on /api/plans/state")
	}
	stateReq2 := httptest.NewRequest(http.MethodGet, "/api/plans/state", nil)
	for _, c := range cookies {
		stateReq2.AddCookie(c)
	}
	stateReq2.Header.Set("If-None-Match", stateETag)
	stateRec2 := httptest.NewRecorder()
	handler.ServeHTTP(stateRec2, stateReq2)
	if stateRec2.Code != http.StatusNotModified {
		t.Fatalf("conditional /api/plans/state status = %d, want 304", stateRec2.Code)
	}
}

// TestPoolMultiProviderSyncPlansAndInspectionWithFakeGateway verifies the entire thin-wrapper
// architecture completely offline using FakeCPAGateway:
// - 1 credential with 3 windows = 1 PoolResource + 3 pool_resource_windows rows
// - Multi-provider plans (Codex + Claude + Antigravity + OpenAI-compatible provider)
// - Single universal user API key receives targets for all active plans
// - AdapterRegistry.MatchUsage attributes usage to each provider's plan independently
func TestPoolMultiProviderSyncPlansAndInspectionWithFakeGateway(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	ctx := context.Background()
	a, err := NewWithOptions(ctx, NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	fakeGW := pool.NewFakeCPAGateway()
	fakeGW.AuthFiles = []pool.RawAuthFile{
		{
			ID: "codex-1.json", Name: "codex-1.json", AuthIndex: "idx-codex-1",
			Provider: "codex", Account: "codex@team.dev",
			Raw: map[string]any{"id": "codex-1.json", "name": "codex-1.json", "auth_index": "idx-codex-1", "provider": "codex", "email": "codex@team.dev"},
		},
		{
			ID: "claude-1.json", Name: "claude-1.json", AuthIndex: "idx-claude-1",
			Provider: "claude", Account: "claude@team.dev",
			Raw: map[string]any{"id": "claude-1.json", "name": "claude-1.json", "auth_index": "idx-claude-1", "provider": "claude", "email": "claude@team.dev"},
		},
		{
			ID: "ag-1.json", Name: "ag-1.json", AuthIndex: "idx-ag-1",
			Provider: "antigravity", Account: "ag@team.dev",
			Raw: map[string]any{"id": "ag-1.json", "name": "ag-1.json", "auth_index": "idx-ag-1", "provider": "antigravity", "project_id": "proj-1"},
		},
	}
	fakeGW.Config = map[string]any{
		"openai-compatibility": []any{
			map[string]any{"name": "openrouter", "base-url": "https://openrouter.ai/api/v1"},
		},
	}
	a.SetPoolGateway(fakeGW)

	synced, err := a.syncPoolResources(ctx)
	if err != nil {
		t.Fatalf("syncPoolResources failed: %v", err)
	}
	if len(synced) != 4 {
		t.Fatalf("expected 4 synced pool resources (3 creds + 1 provider), got %d", len(synced))
	}

	// Verify 1:N resource-to-window modeling: 1 credential with 3 windows -> 1 pool_resources row + 3 pool_resource_windows rows!
	claudeRes, ok, err := a.loadPoolResourceByKey(ctx, "cred:claude:idx-claude-1")
	if err != nil || !ok {
		t.Fatalf("missing synced claude resource: ok=%v err=%v", ok, err)
	}
	now := time.Now()
	if err := a.observePoolResourceWindows(ctx, claudeRes, []pool.ObservedWindow{
		{WindowKey: pool.Window5h, WindowLabel: "5h", RemainingPercent: 80, PeriodSeconds: pool.FiveHourPeriodSeconds, ResetAtMS: now.Add(3 * time.Hour).UnixMilli()},
		{WindowKey: pool.WindowDaily, WindowLabel: "daily", RemainingPercent: 60, PeriodSeconds: pool.DailyPeriodSeconds, ResetAtMS: now.Add(12 * time.Hour).UnixMilli()},
		{WindowKey: pool.WindowWeekly, WindowLabel: "weekly", RemainingPercent: 90, PeriodSeconds: pool.WeeklyPeriodSeconds, ResetAtMS: now.Add(4 * 24 * time.Hour).UnixMilli()},
	}, map[string]float64{"5h": 4, "daily": 12, "weekly": 10}, nil, now); err != nil {
		t.Fatalf("observePoolResourceWindows 3 windows failed: %v", err)
	}
	winMap, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(winMap["cred:claude:idx-claude-1"]) != 3 {
		t.Fatalf("expected 3 windows for 1 claude resource, got %d", len(winMap["cred:claude:idx-claude-1"]))
	}

	// Bind plans across Claude credential + OpenRouter provider for a single user with 1 universal API key!
	aliceID := seedQuotaTestUser(t, a, "alice-multi")
	aliceKey := "sk-alice-multi-provider-001"
	seedQuotaTestAPIKey(t, a, aliceID, aliceKey)
	seedQuotaTestPrice(t, a, "claude", "claude-sonnet-4", 1.0)
	seedQuotaTestPrice(t, a, "openai-compatible-openrouter", "deepseek-v3", 1.0)

	enabled := true
	pClaude, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "claude-weekly-pool",
		Name:                 "Claude Weekly Pool",
		Enabled:              &enabled,
		ResourceKey:          "cred:claude:idx-claude-1",
		ResourceSharePercent: 98,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindowWeekly,
		BaselineUSD:          50,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		Members:              []planMemberInput{{UserID: aliceID, SharePercent: 50}},
	})
	if err != nil {
		t.Fatalf("createPlan claude: %v", err)
	}
	// Claude weekly forecast = $10 / 10% = $100; 98% share = $98; 50% member = $49!
	if math.Abs(pClaude.EffectivePoolUSD-98.0) > 0.01 || math.Abs(pClaude.Members[0].AllocatedUSD-49.0) > 0.01 {
		t.Fatalf("unexpected claude forecast pool/alloc: pool=%.2f alloc=%.2f", pClaude.EffectivePoolUSD, pClaude.Members[0].AllocatedUSD)
	}

	pOR, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "openrouter-fixed",
		Name:                 "OpenRouter Fixed",
		Enabled:              &enabled,
		ResourceKey:          "provider:openai-compatible-openrouter",
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          30,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: aliceID, FixedBalanceUSD: 10}},
	})
	if err != nil {
		t.Fatalf("createPlan openrouter: %v", err)
	}

	// Single key gets BOTH Claude credential target AND OpenRouter provider target!
	snap, err := a.buildRouterRulesSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	targets := snap.Keys[cpaCallerScope(aliceKey)].Targets
	if len(targets) != 2 {
		t.Fatalf("expected 2 multi-provider targets, got %+v", targets)
	}

	// Usage on Claude bills ONLY pClaude; usage on OpenRouter bills ONLY pOR!
	_, _, err = a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"claude","auth_index":"idx-claude-1","model":"claude-sonnet-4","request_id":"req-cl-1","input_tokens":5000000,"total_tokens":5000000}`))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"openai-compatible-openrouter","model":"deepseek-v3","request_id":"req-or-1","input_tokens":2000000,"total_tokens":2000000}`))
	if err != nil {
		t.Fatal(err)
	}
	clAfter, _ := a.getPlanRow(ctx, pClaude.ID)
	orAfter, _ := a.getPlanRow(ctx, pOR.ID)
	if math.Abs(clAfter.Members[0].UsedUSD-5.0) > 0.01 {
		t.Fatalf("claude plan used = %.2f, want 5.00", clAfter.Members[0].UsedUSD)
	}
	if math.Abs(orAfter.Members[0].UsedUSD-2.0) > 0.01 {
		t.Fatalf("openrouter plan used = %.2f, want 2.00", orAfter.Members[0].UsedUSD)
	}
}
