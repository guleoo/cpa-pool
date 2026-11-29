package apptest

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"cpa-pool/backend/internal/app/plans"
)

func TestPlanResetAndCycleOptions(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	ctx := context.Background()
	a, err := NewWithOptions(ctx, NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup",
		map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	userID := seedQuotaTestUser(t, a, "member")
	key := seedTestCodexResource(t, a, "reset-auth-index", "reset.json", "member@example.com")
	now := time.Now().Truncate(time.Second)
	start := now.Add(-time.Minute).Format(time.RFC3339)
	end := now.Add(10 * time.Minute).Format(time.RFC3339)
	p := planSavePayload{
		PlanID: "resettable", Name: "Resettable", ResourceKey: key,
		ResourceSharePercent: 100, BudgetMode: PlanBudgetWindowForecast,
		WindowKey: PlanWindowMonthly, BaselineUSD: 50,
		CycleMode: PlanCycleFixedCycle, CycleDurationSeconds: 300,
		StartsAt: &start, EndsAt: &end, AllocationMode: PlanAllocationFixed,
		Members: []planMemberInput{{UserID: userID, FixedBalanceUSD: 10}},
	}
	var initial PlanRow
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/plans", p, cookies, &initial)
	checkDuration := func(row PlanRow, want time.Duration) {
		t.Helper()
		if row.CurrentCycleStartAt == nil || row.CurrentCycleEndAt == nil {
			t.Fatalf("missing cycle bounds: %+v", row)
		}
		s, errStart := time.Parse(time.RFC3339, *row.CurrentCycleStartAt)
		e, errEnd := time.Parse(time.RFC3339, *row.CurrentCycleEndAt)
		if errStart != nil || errEnd != nil || e.Sub(s) != want {
			t.Fatalf("cycle bounds %s–%s, want %s", *row.CurrentCycleStartAt, *row.CurrentCycleEndAt, want)
		}
	}
	checkDuration(initial, 5*time.Minute)
	seedQuotaTestPrice(t, a, "codex", "reset-model", 10)
	seedQuotaTestAPIKey(t, a, userID, "plan-reset-test-key")
	record, inserted, err := a.saveUsageMessage(ctx, []byte(`{
		"api_key":"plan-reset-test-key","provider":"codex","auth_index":"reset-auth-index",
		"model":"reset-model","request_id":"before-plan-reset","input_tokens":1000000
	}`))
	if err != nil || !inserted || record.PlanID != p.PlanID {
		t.Fatalf("usage did not settle against the plan: %q, inserted=%v, err=%v", record.PlanID, inserted, err)
	}
	memberCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login",
		map[string]any{"username": "member", "password": "password123"}, nil, nil)
	for _, scope := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"admin", cookies}, {"account", memberCookies},
	} {
		var response struct {
			Items []struct {
				PlanID   string `json:"plan_id"`
				PlanName string `json:"plan_name"`
			} `json:"items"`
		}
		requestJSONForPricingTest(t, handler, http.MethodGet, "/api/usage/records?scope="+scope.name, nil, scope.cookies, &response)
		if len(response.Items) != 1 || response.Items[0].PlanID != p.PlanID || response.Items[0].PlanName != p.Name {
			t.Fatalf("%s records did not show the settled plan: %+v", scope.name, response.Items)
		}
	}

	path := fmt.Sprintf("/api/plans/%d", initial.ID)
	var reset PlanRow
	requestJSONForPricingTest(t, handler, http.MethodPost, path+"/reset", map[string]bool{}, cookies, &reset)
	if reset.CurrentCycleKey != initial.CurrentCycleKey || reset.Members[0].UsedUSD != 0 || reset.Members[0].Exhausted {
		t.Fatalf("balance reset moved the cycle or left the member exhausted: %+v", reset)
	}

	var charges int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM plan_charges WHERE usage_record_id = ?", record.ID).Scan(&charges); err != nil || charges != 1 {
		t.Fatalf("reset removed historical charges: %d (%v)", charges, err)
	}

	requestJSONForPricingTest(t, handler, http.MethodPost, path+"/reset", map[string]bool{"restart_cycle": true}, cookies, &reset)
	if reset.CurrentCycleKey == initial.CurrentCycleKey || *reset.EndsAt != *initial.EndsAt {
		t.Fatalf("fixed cycle restart did not preserve the overall plan deadline: %+v", reset)
	}
	checkDuration(reset, 5*time.Minute)
	requestJSONForPricingTest(t, handler, http.MethodPatch, path, map[string]bool{"enabled": false}, cookies, &reset)
	if reset.Enabled || reset.ActiveNow || !initial.Enabled {
		t.Fatalf("plan toggle did not disable routing: %+v", reset)
	}
	requestJSONForPricingTest(t, handler, http.MethodPatch, path, map[string]bool{"enabled": true}, cookies, &reset)
	if !reset.Enabled || !reset.ActiveNow {
		t.Fatalf("plan toggle did not re-enable routing: %+v", reset)
	}

	p.CycleMode = plans.PlanCycleOneTime
	requestJSONForPricingTest(t, handler, http.MethodPut, path, p, cookies, &initial)
	requestJSONForPricingTest(t, handler, http.MethodPost, path+"/reset", map[string]bool{"restart_cycle": true}, cookies, &reset)
	if reset.CurrentCycleKey == initial.CurrentCycleKey {
		t.Fatalf("one-time plan kept old bounds: %+v", reset)
	}
	checkDuration(reset, 11*time.Minute)

	p.CycleMode = plans.PlanCycleNeverExpires
	requestJSONForPricingTest(t, handler, http.MethodPut, path, p, cookies, &initial)
	if !initial.ActiveNow || initial.CurrentCycleEndAt != nil || initial.StartsAt != nil || initial.EndsAt != nil {
		t.Fatalf("never-expiring plan has an unexpected end or status: %+v", initial)
	}
	if _, err := a.db.Exec("UPDATE plan_members SET used_usd = 7 WHERE plan_id = ?", initial.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.reconcileAllPlans(ctx, true, "verify permanent cycle"); err != nil {
		t.Fatal(err)
	}
	stillUsed, err := a.getPlanRow(ctx, initial.ID)
	if err != nil || stillUsed.Members[0].UsedUSD != 7 {
		t.Fatalf("recalculation reset a permanent balance: %+v, %v", stillUsed, err)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, path+"/reset", map[string]bool{}, cookies, &reset)
	if reset.CurrentCycleKey != initial.CurrentCycleKey || reset.CurrentCycleEndAt != nil || reset.Members[0].RemainingUSD != 10 {
		t.Fatalf("permanent plan reset changed its cycle or failed to restore balances: %+v", reset)
	}
}
