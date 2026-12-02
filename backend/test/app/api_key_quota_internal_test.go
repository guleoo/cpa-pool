package apptest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestAPIKeyQuotaSyncMissingRawKeyDoesNotBlockRevocation(t *testing.T) {
	t.Parallel()
	remote := &apiKeyTestCPA{keys: []string{"unrelated"}}
	a := newCustomAPIKeyTestApp(t, remote)
	ctx := context.Background()
	uid := seedQuotaTestUser(t, a, "member")
	zero, ten := 0.0, 10.0
	exhausted, err := a.createAPIKeyForUser(ctx, uid, "member", apiKeyPayload{APIKey: "exhausted-key", Description: stringPtr("exhausted"), LimitUSD: &zero})
	if err != nil {
		t.Fatal(err)
	}
	missing, err := a.createAPIKeyForUser(ctx, uid, "member", apiKeyPayload{APIKey: "missing-raw", Description: stringPtr("missing"), LimitUSD: &ten})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(`UPDATE user_api_keys SET api_key=NULL WHERE api_key_hash=?`, missing.APIKeyHash); err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.keys = []string{"unrelated", "exhausted-key"}
	remote.mu.Unlock()
	a.runtime().UsageMu.Lock()
	err = a.syncAPIKeyQuotas(ctx, "")
	a.runtime().UsageMu.Unlock()
	if err == nil {
		t.Fatal("missing raw key was not reported")
	}
	keys, _ := remote.snapshot()
	if len(keys) != 1 || keys[0] != "unrelated" {
		t.Fatalf("missing raw key blocked revocation or removed unrelated key: %v", keys)
	}
	e, err := a.apiKeyQuotaStatus(ctx, exhausted.APIKeyHash)
	if err != nil || e.SyncError != nil {
		t.Fatalf("successful revocation marked failed: %+v %v", e, err)
	}
	m, err := a.apiKeyQuotaStatus(ctx, missing.APIKeyHash)
	if err != nil || m.SyncError == nil {
		t.Fatalf("missing key sync status: %+v %v", m, err)
	}
}

func TestAPIKeyQuotaAndPlanBalanceBothApplyWithoutDoubleCharging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	remote := &apiKeyTestCPA{}
	a := newCustomAPIKeyTestApp(t, remote)
	uid := seedQuotaTestUser(t, a, "member")
	seedQuotaTestPrice(t, a, "codex", "budget-model", 1)
	resKey := seedTestCodexResource(t, a, "idx-codex-1", "codex-1.json", "codex1@example.com")
	enabled := true
	plan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "test-codex-plan",
		Name:                 "Test Codex Plan",
		Enabled:              &enabled,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindowWeekly,
		BaselineUSD:          10,
		CycleMode:            PlanCycleFixedCycle,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: uid, FixedBalanceUSD: 5.0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cap := 1.5
	key, err := a.createAPIKeyForUser(ctx, uid, "member", apiKeyPayload{APIKey: "limited-budget-key", Description: stringPtr("limited"), LimitUSD: &cap})
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.createAPIKeyForUser(ctx, uid, "member", apiKeyPayload{APIKey: "other-budget-key", Description: stringPtr("other")})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"api_key":"` + *key.APIKey + `","provider":"codex","auth_index":"idx-codex-1","model":"budget-model","request_id":"shared-charge","input_tokens":2000000,"total_tokens":2000000}`)
	saveKeyAccountingUsage(t, a, raw, true)
	saveKeyAccountingUsage(t, a, raw, false)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 2, 0)
	updatedPlan, err := a.getPlanRow(ctx, plan.ID)
	if err != nil || len(updatedPlan.Members) != 1 || updatedPlan.Members[0].UsedUSD != 2 {
		t.Fatalf("plan member balance charged twice or omitted: %+v %v", updatedPlan, err)
	}
	keys, _ := remote.snapshot()
	if slices.Contains(keys, *key.APIKey) || !slices.Contains(keys, *other.APIKey) {
		t.Fatalf("key exhaustion affected another key: %v", keys)
	}
	cap = 10
	if _, err = a.updateAPIKeyQuota(ctx, uid, key.APIKeyHash, &cap); err != nil {
		t.Fatal(err)
	}
	keys, _ = remote.snapshot()
	if !slices.Contains(keys, *key.APIKey) {
		t.Fatal("available key did not restore")
	}
}

func TestAPIKeyQuotaHTTPEnforcesOwnerAndAdminPermissions(t *testing.T) {
	t.Parallel()
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{})
	handler := a.Routes()
	adminCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "admin"}, nil, nil)
	var adminKey UserApiKeySummary
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/api-keys", map[string]any{"api_key": "admin-private-key", "description": "admin"}, adminCookies, &adminKey)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "test-password", "nickname": "member"}, adminCookies, nil)
	memberCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "test-password"}, nil, nil)
	for _, test := range []struct {
		path   string
		status int
	}{
		{"/api/api-keys/" + adminKey.APIKeyHash + "/quota", http.StatusNotFound},
		{"/api/users/1/api-keys/" + adminKey.APIKeyHash + "/quota", http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodPut, test.path, strings.NewReader(`{"limit_usd":0}`))
		request.Header.Set("Content-Type", "application/json")
		for _, c := range memberCookies {
			request.AddCookie(c)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("%s status=%d want%d: %s", test.path, response.Code, test.status, response.Body.String())
		}
	}
	var memberKey UserApiKeySummary
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/api-keys", map[string]any{"api_key": "member-key", "description": "member"}, memberCookies, &memberKey)
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/api-keys/"+memberKey.APIKeyHash+"/quota", map[string]any{"limit_usd": 7}, memberCookies, &memberKey)
	if memberKey.Quota.LimitUSD == nil || *memberKey.Quota.LimitUSD != 7 {
		t.Fatal("owner could not edit its own cap")
	}
}
