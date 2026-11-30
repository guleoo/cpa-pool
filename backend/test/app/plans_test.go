package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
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

	// 4. Enabled plans may hold more than 100% of a credential in total; the
	// editor only warns about it.
	overflow, err := a.createPlan(ctx, planSavePayload{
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
	})
	if err != nil {
		t.Fatalf("creating a plan past 100%% credential share should be allowed: %v", err)
	}
	if !overflow.Enabled || math.Abs(overflow.EffectivePoolUSD-1.0) > 0.01 {
		t.Fatalf("overflow plan enabled=%v pool=%.4f, want enabled with 1.00", overflow.Enabled, overflow.EffectivePoolUSD)
	}
	// Keep the remaining steps' credential layout unchanged.
	if _, err := a.db.ExecContext(ctx, `UPDATE plans SET enabled = 0 WHERE id = ?`, overflow.ID); err != nil {
		t.Fatal(err)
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
	codexRes, ok, err := a.loadPoolResourceByKey(ctx, codexKey)
	if err != nil || !ok {
		t.Fatalf("loadPoolResourceByKey(%s): ok=%v err=%v", codexKey, ok, err)
	}
	if err := a.observePoolResourceWindows(ctx, codexRes, []pool.ObservedWindow{{
		WindowKey:        pool.Window5h,
		WindowLabel:      "5h",
		ProviderWindowID: "five_hour",
		PeriodSeconds:    planFiveHourPeriodSeconds,
		RemainingPercent: 75.0,
		UsedPercent:      25.0,
		CycleStartMS:     reset1.Add(-5 * time.Hour).UnixMilli(),
		CycleEndMS:       reset1.UnixMilli(),
		ResetAtMS:        reset1.UnixMilli(),
	}}, map[string]float64{pool.Window5h: 5.0}, map[string]float64{}, time.Now()); err != nil {
		t.Fatal(err)
	}

	if _, err := a.reconcileAllPlans(ctx, false, "forecast update"); err != nil {
		t.Fatal(err)
	}
	pCodexAfter, err := a.getPlanRow(ctx, pCodex.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Capacity = 100*$5/(25+0.5) = $19.61 (25% is a whole-number reading, true value in [25,26));
	// 3% safety buffer => $19.02 pool, alice 50% => $9.51.
	if math.Abs(pCodexAfter.EffectivePoolUSD-19.02) > 0.01 {
		t.Fatalf("pCodexAfter EffectivePoolUSD = %.2f, want 19.02", pCodexAfter.EffectivePoolUSD)
	}
	if math.Abs(pCodexAfter.Members[0].AllocatedUSD-9.51) > 0.01 {
		t.Fatalf("alice codex allocated = %.2f, want 9.51", pCodexAfter.Members[0].AllocatedUSD)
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
	if err := a.observePoolResourceWindows(ctx, codexRes, []pool.ObservedWindow{{
		WindowKey:        pool.Window5h,
		WindowLabel:      "5h",
		ProviderWindowID: "five_hour",
		PeriodSeconds:    planFiveHourPeriodSeconds,
		RemainingPercent: 55.0,
		UsedPercent:      45.0,
		CycleStartMS:     reset1.Add(-5 * time.Hour).UnixMilli(),
		CycleEndMS:       reset1.Add(10 * time.Second).UnixMilli(),
		ResetAtMS:        reset1.Add(10 * time.Second).UnixMilli(),
	}}, map[string]float64{pool.Window5h: 9.0}, map[string]float64{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.reconcileAllPlans(ctx, false, "jitter check"); err != nil {
		t.Fatal(err)
	}
	pCodexJitter, _ := a.getPlanRow(ctx, pCodex.ID)
	if math.Abs(pCodexJitter.Members[0].UsedUSD-4.0) > 0.01 {
		t.Fatalf("10s reset_at jitter falsely reset used_usd: got %.2f, want 4.00", pCodexJitter.Members[0].UsedUSD)
	}

	// Real 5h window rollover (+5h) -> must reset used_usd back to 0!
	reset2 := reset1.Add(5 * time.Hour)
	if err := a.observePoolResourceWindows(ctx, codexRes, []pool.ObservedWindow{{
		WindowKey:        pool.Window5h,
		WindowLabel:      "5h",
		ProviderWindowID: "five_hour",
		PeriodSeconds:    planFiveHourPeriodSeconds,
		RemainingPercent: 100.0,
		UsedPercent:      0.0,
		CycleStartMS:     reset2.Add(-5 * time.Hour).UnixMilli(),
		CycleEndMS:       reset2.UnixMilli(),
		ResetAtMS:        reset2.UnixMilli(),
	}}, map[string]float64{pool.Window5h: 0.0}, map[string]float64{pool.Window5h: 20.0}, time.Now()); err != nil {
		t.Fatal(err)
	}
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

	// Saving the push URL also triggers a background push, so the fake CPA
	// can be hit concurrently.
	var pushMu sync.Mutex
	var gotAuthHeader, gotRouterToken string
	cpaMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushMu.Lock()
		gotAuthHeader = r.Header.Get("Authorization")
		gotRouterToken = r.Header.Get("X-Router-Token")
		pushMu.Unlock()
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
	pushMu.Lock()
	authHeader, routerToken := gotAuthHeader, gotRouterToken
	pushMu.Unlock()
	if authHeader != "Bearer mgmt-secret-123" {
		t.Fatalf("manual management push missing Authorization header: got %q", authHeader)
	}
	if routerToken != view.SyncToken {
		t.Fatalf("manual management push X-Router-Token = %q, want %q", routerToken, view.SyncToken)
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
	// Claude weekly capacity = 100*$10/10.5 = $95.24; minus 3% buffer = $92.38; 98% share = $90.53; 50% member = $45.27.
	if math.Abs(pClaude.EffectivePoolUSD-90.53) > 0.01 || math.Abs(pClaude.Members[0].AllocatedUSD-45.27) > 0.01 {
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

func TestUnifiedObserveWindowsAutoComputesForecastCosts(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	now := time.Now().Truncate(time.Second)
	resetAt := now.Add(3 * time.Hour)
	cycleStart := resetAt.Add(-5 * time.Hour)
	seedQuotaTestPrice(t, a, "claude", "claude-sonnet-4", 1.0)
	seedQuotaTestPrice(t, a, "devin", "devin-model", 1.0)

	// 1. ObservePoolResourceWindows with nil cost maps (inspection / PlanRunner path)
	// must automatically compute current/previous cycle costs from local usage_records.
	claudeRes := a.adapters().NormalizeCredential(pool.RawAuthFile{
		ID:        "claude-auto.json",
		Name:      "claude-auto.json",
		AuthIndex: "idx-claude-auto",
		Provider:  "claude",
		Account:   "claude-auto@example.com",
	})
	if err := a.ensurePoolResourceExists(ctx, claudeRes); err != nil {
		t.Fatal(err)
	}
	// Seed coverage record before cycleStart + $3.00 usage inside the active 5h cycle.
	for _, entry := range []struct {
		id     string
		when   time.Time
		tokens int
	}{
		{"cl-cov", cycleStart.Add(-10 * time.Hour), 0},
		{"cl-cur", cycleStart.Add(30 * time.Minute), 3_000_000},
	} {
		if _, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,auth_index,source_account,provider,model,input_tokens,total_tokens,failed,dedupe_key) VALUES(?,?,?,?,?,?,?,?,0,?)`,
			dbTime(entry.when), dbTime(entry.when), "idx-claude-auto", "claude-auto.json", "claude", "claude-sonnet-4", entry.tokens, entry.tokens, entry.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.observePoolResourceWindows(ctx, claudeRes, []pool.ObservedWindow{{
		WindowKey:        pool.Window5h,
		WindowLabel:      "five_hour",
		ProviderWindowID: "five_hour",
		PeriodSeconds:    pool.FiveHourPeriodSeconds,
		RemainingPercent: 70.0,
		UsedPercent:      30.0,
		CycleStartMS:     cycleStart.UnixMilli(),
		CycleEndMS:       resetAt.UnixMilli(),
		ResetAtMS:        resetAt.UnixMilli(),
	}}, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	byRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	win, ok := byRes[claudeRes.ResourceKey][pool.Window5h]
	if !ok {
		t.Fatalf("missing claude 5h window in %+v", byRes)
	}
	// Capacity = 100*$3/30.5 = $9.84; remaining = 9.84*(1-30.5%) - 3% buffer = $6.54.
	if math.Abs(win.CurrentCostUSD-3.0) > 0.01 || math.Abs(win.ForecastTotalUSD-9.84) > 0.01 || math.Abs(win.ForecastRemainingUSD-6.54) > 0.01 || win.ForecastBasis != "quota" {
		t.Fatalf("unexpected auto-costed forecast window: %+v", win)
	}

	// 2. End-to-end Credentials.Quota for Devin via FakeCPAGateway flows through
	// ObserveQuota -> DevinAdapter -> ObservedWindowUsage -> pool_resource_windows.
	dailyReset := now.Add(12 * time.Hour)
	dailyStart := dailyReset.Add(-24 * time.Hour)
	for _, entry := range []struct {
		id     string
		when   time.Time
		tokens int
	}{
		{"dv-cov", dailyStart.Add(-30 * time.Hour), 0},
		{"dv-cur", dailyStart.Add(2 * time.Hour), 4_000_000},
	} {
		if _, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,auth_index,source_account,provider,model,input_tokens,total_tokens,failed,dedupe_key) VALUES(?,?,?,?,?,?,?,?,0,?)`,
			dbTime(entry.when), dbTime(entry.when), "idx-devin-1", "devin.json", "devin", "devin-model", entry.tokens, entry.tokens, entry.id); err != nil {
			t.Fatal(err)
		}
	}
	gw := pool.NewFakeCPAGateway()
	gw.ProxyAPICallFn = func(_ context.Context, req pool.ProxyAPICallRequest) (pool.ProxyAPICallResponse, error) {
		return pool.ProxyAPICallResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(fmt.Sprintf(`{"userStatus":{"planStatus":{"dailyQuotaRemainingPercent":60,"dailyQuotaResetAtUnix":%d}}}`, dailyReset.Unix())),
		}, nil
	}
	a.SetPoolGateway(gw)
	devinItem := credentialItem{ID: "devin.json", Name: "devin.json", AuthIndex: "idx-devin-1", Provider: "devin", Account: "devin@example.com"}
	if _, err := a.Credentials().Quota(ctx, devinItem); err != nil {
		t.Fatalf("devin Quota: %v", err)
	}
	byRes, _, err = a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	devinWin, ok := byRes["cred:devin:idx-devin-1"][pool.WindowDaily]
	if !ok {
		t.Fatalf("missing devin daily window in %+v", byRes)
	}
	// Capacity = 100*$4/40.5 = $9.88; remaining = 9.88*(1-40.5%) - 3% buffer = $5.58.
	if math.Abs(devinWin.CurrentCostUSD-4.0) > 0.01 || math.Abs(devinWin.ForecastTotalUSD-9.88) > 0.01 || math.Abs(devinWin.ForecastRemainingUSD-5.58) > 0.01 || devinWin.ForecastBasis != "quota" {
		t.Fatalf("unexpected devin forecast window: %+v", devinWin)
	}
}

func TestWindowForecastScopedDeltasAndPolicyReset(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	seedQuotaTestPrice(t, a, "claude", "claude-sonnet-4", 1.0)

	res := a.adapters().NormalizeCredential(pool.RawAuthFile{
		ID: "claude-scope.json", Name: "claude-scope.json", AuthIndex: "idx-claude-scope",
		Provider: "claude", Account: "scope@example.com",
	})
	if err := a.ensurePoolResourceExists(ctx, res); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	resetAt := now.Add(4 * time.Hour)
	weeklyReset := now.Add(3 * 24 * time.Hour)
	windows := func(used5h float64) []pool.ObservedWindow {
		return []pool.ObservedWindow{
			{WindowKey: pool.Window5h, WindowLabel: "five_hour", PeriodSeconds: pool.FiveHourPeriodSeconds,
				RemainingPercent: 100 - used5h, UsedPercent: used5h, ResetAtMS: resetAt.UnixMilli(),
				ModelScope: map[string]any{"kind": "all", "complete": true}},
			{WindowKey: "weekly:opus", WindowLabel: "seven_day_opus", PeriodSeconds: pool.WeeklyPeriodSeconds,
				RemainingPercent: 80, UsedPercent: 20, ResetAtMS: weeklyReset.UnixMilli(),
				ModelScope: map[string]any{"kind": "family", "key": "opus", "complete": true}},
		}
	}
	load := func() map[string]PoolResourceWindow {
		byRes, _, err := a.loadPoolResourceWindowsMap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return byRes[res.ResourceKey]
	}

	// $10.25 at 20% (true 20.5%) => capacity $50, remaining 50*(1-20.5%) - 3% = $38.25.
	if err := a.observePoolResourceWindows(ctx, res, windows(20), map[string]float64{pool.Window5h: 10.25, "weekly:opus": 20.25}, map[string]float64{}, now); err != nil {
		t.Fatal(err)
	}
	w := load()
	if !near2(w[pool.Window5h].ForecastTotalUSD, 50) || !near2(w[pool.Window5h].ForecastRemainingUSD, 38.25) {
		t.Fatalf("5h after observe: %+v", w[pool.Window5h])
	}
	opusBefore := w["weekly:opus"]

	// A $1 Sonnet request counts toward 5h only, never toward the Opus window.
	if _, created, err := a.saveUsageMessage(ctx, []byte(`{"provider":"claude","auth_index":"idx-claude-scope","model":"claude-sonnet-4","request_id":"scope-1","input_tokens":1000000,"total_tokens":1000000}`)); err != nil || !created {
		t.Fatalf("saveUsageMessage: created=%v err=%v", created, err)
	}
	w = load()
	if !near2(w[pool.Window5h].CurrentCostUSD, 11.25) || !near2(w[pool.Window5h].ForecastRemainingUSD, 37.25) || !near2(w[pool.Window5h].ForecastTotalUSD, 50) {
		t.Fatalf("5h after request: %+v (capacity must stay fixed, remaining drop by $1)", w[pool.Window5h])
	}
	if w["weekly:opus"].CurrentCostUSD != opusBefore.CurrentCostUSD || w["weekly:opus"].ForecastRemainingUSD != opusBefore.ForecastRemainingUSD {
		t.Fatalf("opus window charged for a sonnet request: before %+v after %+v", opusBefore, w["weekly:opus"])
	}

	// Provider resets usage to 2% mid-cycle (same reset time): warm-up keeps the capacity frozen.
	if err := a.observePoolResourceWindows(ctx, res, windows(2), map[string]float64{pool.Window5h: 12.25, "weekly:opus": 20.25}, map[string]float64{}, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	w = load()
	if w[pool.Window5h].ForecastBasis != "warmup" || !near2(w[pool.Window5h].ForecastTotalUSD, 50) {
		t.Fatalf("5h after policy reset: %+v, want warmup with frozen capacity", w[pool.Window5h])
	}

	// Cost lookup failing for an observation must not wipe the estimate.
	if err := a.observePoolResourceWindows(ctx, res, windows(2), map[string]float64{}, map[string]float64{}, now.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := load()[pool.Window5h]; !near2(got.ForecastTotalUSD, 50) || !near2(got.CurrentCostUSD, 12.25) {
		t.Fatalf("5h after cost lookup failure: %+v", got)
	}
}

func near2(a, b float64) bool { return math.Abs(a-b) <= 0.01 }

func TestDisabledUserRemainsDeniedInRouterRulesWhenAllowUnboundEnabled(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	u1 := seedQuotaTestUser(t, a, "disabled-user")
	userKey := "sk-disabled-user-key-001"
	seedQuotaTestAPIKey(t, a, u1, userKey)
	orKey := seedTestOpenAICompatResource(t, a, "OpenRouter")
	enabled := true
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "or-plan",
		Name:                 "OR Plan",
		Enabled:              &enabled,
		ResourceKey:          orKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          50,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 20}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE router_sync_settings SET default_allow_unbound = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, dbTime(time.Now()), u1); err != nil {
		t.Fatal(err)
	}
	a.Plans().InvalidateRouterSnapshotCache()

	snap, err := a.buildRouterRulesSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.DefaultAllowUnbound {
		t.Fatal("expected DefaultAllowUnbound = true")
	}
	rule, found := snap.Keys[cpaCallerScope(userKey)]
	if !found {
		t.Fatal("disabled user key was omitted from router rules, allowing bypass under default_allow_unbound=true")
	}
	if len(rule.Targets) != 0 {
		t.Fatalf("disabled user should have 0 targets, got %+v", rule.Targets)
	}
}

func TestPlanModelLimitsAndPriorityChargeOrder(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	u := seedQuotaTestUser(t, a, "carol")
	seedQuotaTestPrice(t, a, "codex", "gpt-6.2-sol", 1.0)
	seedQuotaTestPrice(t, a, "codex", "gpt-6.2-astra", 1.0)
	key := "sk-carol-model-limits-001"
	seedQuotaTestAPIKey(t, a, u, key)
	resKey := seedTestCodexResource(t, a, "auth-codex-m", "codex-m.json", "m@example.com")

	enabled := true
	plan := func(id string, share float64, priority int, models []string) PlanRow {
		row, err := a.createPlan(ctx, planSavePayload{
			PlanID: id, Name: id, Enabled: &enabled,
			ResourceKey: resKey, ResourceSharePercent: share,
			BudgetMode: PlanBudgetFixed, WindowKey: PlanWindowNone, BaselineUSD: 100,
			CycleMode: PlanCycleNeverExpires, AllocationMode: PlanAllocationFixed,
			Priority: priority, AllowedModels: models,
			Members: []planMemberInput{{UserID: u, FixedBalanceUSD: 50}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	// Y is created first and allows every model; X only allows sol.
	y := plan("plan-y", 40, 0, nil)
	x := plan("plan-x", 60, 0, []string{"GPT-6.2-Sol"})
	if len(x.AllowedModels) != 1 || x.AllowedModels[0] != "gpt-6.2-sol" || len(y.AllowedModels) != 0 {
		t.Fatalf("allowed models not saved: x=%v y=%v", x.AllowedModels, y.AllowedModels)
	}

	snap, err := a.buildRouterRulesSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	targets := snap.Keys[cpaCallerScope(key)].Targets
	if len(targets) != 2 {
		t.Fatalf("targets = %+v", targets)
	}
	for _, tg := range targets {
		if tg.PlanID == x.ID && (len(tg.AllowedModels) != 1 || tg.AllowedModels[0] != "gpt-6.2-sol") {
			t.Fatalf("plan X target should carry its models: %+v", tg)
		}
		if tg.PlanID == y.ID && len(tg.AllowedModels) != 0 {
			t.Fatalf("plan Y target should be unrestricted: %+v", tg)
		}
	}

	charge := func(reqID, model string) {
		t.Helper()
		_, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+key+`","provider":"codex","auth_index":"auth-codex-m","model":"`+model+`","request_id":"`+reqID+`","input_tokens":1000000,"total_tokens":1000000}`))
		if err != nil || !created {
			t.Fatalf("saveUsageMessage %s: created=%v err=%v", reqID, created, err)
		}
	}
	used := func(id int) float64 {
		t.Helper()
		row, err := a.getPlanRow(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return row.Members[0].UsedUSD
	}

	// sol goes to the model-specific plan X even though Y is older.
	charge("req-sol-1", "gpt-6.2-sol")
	// astra is not allowed by X, so it goes to Y.
	charge("req-astra-1", "gpt-6.2-astra")
	if !near2(used(x.ID), 1) || !near2(used(y.ID), 1) {
		t.Fatalf("used x=%.2f y=%.2f, want 1 and 1", used(x.ID), used(y.ID))
	}

	// A higher priority on Y wins over X's model restriction.
	if _, err := a.db.Exec(`UPDATE plans SET priority = 10 WHERE id = ?`, y.ID); err != nil {
		t.Fatal(err)
	}
	charge("req-sol-2", "gpt-6.2-sol")
	if !near2(used(x.ID), 1) || !near2(used(y.ID), 2) {
		t.Fatalf("after priority used x=%.2f y=%.2f, want 1 and 2", used(x.ID), used(y.ID))
	}

	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID: "plan-bad", Name: "bad", ResourceKey: resKey, ResourceSharePercent: 1,
		BudgetMode: PlanBudgetFixed, BaselineUSD: 1, CycleMode: PlanCycleNeverExpires,
		AllocationMode: PlanAllocationFixed, Priority: 101,
	}); err == nil {
		t.Fatal("priority above the maximum should be rejected")
	}
}

func TestPlanResourceModelsEndpoint(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v0/management/auth-files/models" && r.URL.Query().Get("name") == "codex-live.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{{"id": "gpt-6.2-sol"}, {"id": "gpt-6.2-astra"}, {"id": "gpt-6.2-sol"}}})
		case r.URL.Path == "/v0/management/auth-files/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
		case r.URL.Path == "/v0/management/model-definitions/codex":
			_ = json.NewEncoder(w).Encode(map[string]any{"channel": "codex", "models": []map[string]any{{"id": "gpt-6.2-def"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()

	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	handler := a.Routes()
	admin := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "admin-password", "nickname": "Admin",
	}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{
		"cliaproxy_url": cpa.URL, "management_key": "mgmt-secret",
	}, admin, nil)

	live := seedTestCodexResource(t, a, "auth-live", "codex-live.json", "live@example.com")
	idle := seedTestCodexResource(t, a, "auth-idle", "codex-idle.json", "idle@example.com")
	compat := a.adapters().NormalizeProvider("openai-compatibility", map[string]any{
		"name":   "myx",
		"models": []any{map[string]any{"name": "deepseek-v3", "alias": "ds"}, map[string]any{"name": "qwen"}},
	})
	if err := a.ensurePoolResourceExists(context.Background(), compat); err != nil {
		t.Fatal(err)
	}

	type resp struct {
		Models []string `json:"models"`
		Source string   `json:"source"`
	}
	get := func(key string) resp {
		var out resp
		requestJSONForPricingTest(t, handler, http.MethodGet, "/api/plans/resource-models?resource_key="+url.QueryEscape(key), nil, admin, &out)
		return out
	}
	if got := get(live); got.Source != "credential" || strings.Join(got.Models, ",") != "gpt-6.2-astra,gpt-6.2-sol" {
		t.Fatalf("live credential models = %+v", got)
	}
	if got := get(idle); got.Source != "definitions" || strings.Join(got.Models, ",") != "gpt-6.2-def" {
		t.Fatalf("credential without registered models should fall back to definitions: %+v", got)
	}
	if got := get(compat.ResourceKey); got.Source != "config" || strings.Join(got.Models, ",") != "ds,qwen" {
		t.Fatalf("provider models = %+v", got)
	}
}
