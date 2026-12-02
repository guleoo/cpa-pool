package apptest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestAPIKeyQuotaZeroCreationAndOwnerOnlyQuotaRoute(t *testing.T) {
	t.Parallel()
	remote := &apiKeyTestCPA{keys: []string{"unrelated"}}
	a := newCustomAPIKeyTestApp(t, remote)
	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "admin"}, nil, nil)
	var key UserApiKeySummary
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/api-keys", map[string]any{"api_key": "zero-quota-key", "description": "zero", "limit_usd": 0}, cookies, &key)
	if key.Quota.LimitUSD == nil || *key.Quota.LimitUSD != 0 || !key.Quota.Exhausted || key.Quota.UsedUSD != 0 {
		t.Fatalf("zero quota=%+v", key.Quota)
	}
	keys, _ := remote.snapshot()
	if !slices.Equal(keys, []string{"unrelated"}) {
		t.Fatalf("zero-quota creation activated remote key: %v", keys)
	}
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/api-keys/"+key.APIKeyHash+"/quota", map[string]any{"limit_usd": 2}, cookies, &key)
	if key.Quota.Exhausted || key.Quota.LimitUSD == nil || *key.Quota.LimitUSD != 2 {
		t.Fatalf("owner update=%+v", key.Quota)
	}
	keys, _ = remote.snapshot()
	if !slices.Contains(keys, "zero-quota-key") {
		t.Fatalf("increased quota did not activate key: %v", keys)
	}
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/users/1/api-keys/%s/quota", key.APIKeyHash), strings.NewReader(`{"limit_usd":0}`))
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("removed admin quota endpoint returned %d: %s", w.Code, w.Body.String())
	}
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/api-keys/"+key.APIKeyHash+"/quota", map[string]any{"limit_usd": 0}, cookies, &key)
	keys, _ = remote.snapshot()
	if !key.Quota.Exhausted || slices.Contains(keys, "zero-quota-key") {
		t.Fatalf("owner zero quota did not pause key: %+v, keys=%v", key.Quota, keys)
	}
	var listed []UserApiKeySummary
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/api-keys", nil, cookies, &listed)
	if len(listed) != 1 || !listed[0].Quota.Exhausted {
		t.Fatalf("quota missing from ordinary key list: %+v", listed)
	}
	_, beforeGet := remote.snapshot()
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/api-keys", nil, cookies, &listed)
	_, afterGet := remote.snapshot()
	if !slices.Equal(beforeGet, afterGet) {
		t.Fatal("ordinary key listing contacted remote CPA")
	}
	_, err := a.updateAPIKeyQuota(context.Background(), 9999, key.APIKeyHash, nil)
	requireAPIKeyErrorStatus(t, err, http.StatusNotFound)
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/api-keys/"+key.APIKeyHash+"/quota", map[string]any{"limit_usd": nil}, cookies, &key)
	if key.Quota.LimitUSD != nil || key.Quota.Exhausted {
		t.Fatalf("explicit null did not remove limit: %+v", key.Quota)
	}
	negative := -1.0
	_, err = a.createAPIKeyForUser(context.Background(), 1, "admin", apiKeyPayload{APIKey: "negative-limit", Description: stringPtr("invalid"), LimitUSD: &negative})
	requireAPIKeyErrorStatus(t, err, http.StatusUnprocessableEntity)
}

func TestAPIKeyRotationPreservesQuotaAndCannotReactivateExhaustedKey(t *testing.T) {
	t.Parallel()
	remote := &apiKeyTestCPA{}
	a := newCustomAPIKeyTestApp(t, remote)
	ctx := context.Background()
	user := &AuthUser{ID: seedQuotaTestUser(t, a, "member"), Username: "member"}
	limit := 2.0
	created, err := a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: "old-budget-key", Description: stringPtr("budget"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE api_key_quotas SET used_usd=2 WHERE id=(SELECT quota_id FROM api_key_quota_hashes WHERE api_key_hash=?)`, created.APIKeyHash); err != nil {
		t.Fatal(err)
	}
	rotated, err := a.updateCurrentUserAPIKey(ctx, user, created.APIKeyHash, apiKeyPayload{APIKey: "new-budget-key"})
	if err != nil {
		t.Fatal(err)
	}
	if !rotated.Quota.Exhausted || rotated.Quota.UsedUSD != 2 || rotated.Quota.LimitUSD == nil || *rotated.Quota.LimitUSD != 2 {
		t.Fatalf("rotation reset quota: %+v", rotated.Quota)
	}
	oldStatus, err := a.apiKeyQuotaStatus(ctx, created.APIKeyHash)
	if err != nil || oldStatus.UsedUSD != 2 || !oldStatus.Exhausted {
		t.Fatalf("old hash lost stable quota: %+v err=%v", oldStatus, err)
	}
	keys, _ := remote.snapshot()
	if slices.Contains(keys, "old-budget-key") || slices.Contains(keys, "new-budget-key") {
		t.Fatalf("rotation reactivated exhausted quota: %v", keys)
	}
	_, err = a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: "old-budget-key", Description: stringPtr("bypass")})
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)
	updated, err := a.updateCurrentUserAPIKey(ctx, user, rotated.APIKeyHash, apiKeyPayload{Description: stringPtr("renamed")})
	if err != nil || updated.Quota.UsedUSD != 2 || updated.Description != "renamed" {
		t.Fatalf("description update changed quota: %+v err=%v", updated, err)
	}
}

func TestAPIKeyDeletionFailureKeepsBindingAndRebindingKeepsQuota(t *testing.T) {
	t.Parallel()
	remote := &apiKeyTestCPA{}
	a := newCustomAPIKeyTestApp(t, remote)
	ctx := context.Background()
	user := &AuthUser{ID: seedQuotaTestUser(t, a, "member"), Username: "member"}
	limit := 1.0
	key, err := a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: "retain-quota-key", Description: stringPtr("budget"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.putStatus = http.StatusInternalServerError
	remote.mu.Unlock()
	if err := a.deleteCurrentUserAPIKey(ctx, user, key.APIKeyHash); err == nil {
		t.Fatal("remote deletion failure was swallowed")
	}
	if _, err := a.getAPIKey(ctx, key.APIKeyHash); err != nil {
		t.Fatalf("failed remote revocation removed local binding: %v", err)
	}
	remote.mu.Lock()
	remote.putStatus = 0
	remote.mu.Unlock()
	if _, err := a.db.Exec(`UPDATE api_key_quotas SET used_usd=1 WHERE id=(SELECT quota_id FROM api_key_quota_hashes WHERE api_key_hash=?)`, key.APIKeyHash); err != nil {
		t.Fatal(err)
	}
	if err := a.deleteCurrentUserAPIKey(ctx, user, key.APIKeyHash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.getAPIKey(ctx, key.APIKeyHash); err == nil {
		t.Fatal("successful delete left binding")
	}
	status, err := a.apiKeyQuotaStatus(ctx, key.APIKeyHash)
	if err != nil || status.UsedUSD != 1 || !status.Exhausted {
		t.Fatalf("delete wiped quota: %+v %v", status, err)
	}
	raw := "retain-quota-key"
	rebound, err := a.bindUserAPIKey(ctx, user.ID, userAPIKeyBindPayload{APIKey: &raw, Description: "rebound"})
	if err != nil || rebound.Quota.UsedUSD != 1 || !rebound.Quota.Exhausted {
		t.Fatalf("rebind reset quota: %+v err=%v", rebound, err)
	}
	keys, _ := remote.snapshot()
	if slices.Contains(keys, raw) {
		t.Fatalf("rebind reactivated exhausted key: %v", keys)
	}
}

func TestEnableUserAndModelQueriesSkipExhaustedKeys(t *testing.T) {
	t.Parallel()
	remote := &apiKeyTestCPA{}
	a := newCustomAPIKeyTestApp(t, remote)
	ctx := context.Background()
	seedQuotaTestUser(t, a, "admin") // First account cannot be disabled.
	user := &AuthUser{ID: seedQuotaTestUser(t, a, "member"), Username: "member"}
	zero := 0.0
	exhausted, err := a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: "depleted-key", Description: stringPtr("depleted"), LimitUSD: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: "available-key", Description: stringPtr("available")}); err != nil {
		t.Fatal(err)
	}
	if err := a.disableUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.enableUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ := remote.snapshot()
	if !slices.Equal(keys, []string{"available-key"}) {
		t.Fatalf("enable restored exhausted key: %v", keys)
	}
	catalogKeys, err := a.modelCatalogAPIKeys(ctx)
	if err != nil || len(catalogKeys) != 1 || catalogKeys[0].APIKeyHash != hashAPIKey("available-key") {
		t.Fatalf("catalog keys=%+v err=%v", catalogKeys, err)
	}
	if err := a.deleteCurrentUserAPIKey(ctx, user, hashAPIKey("available-key")); err != nil {
		t.Fatal(err)
	}
	models, err := a.availableModelsForUser(ctx, user.ID)
	if err != nil || models.QueryableAPIKeyCount != 0 || len(models.Models) != 0 {
		t.Fatalf("exhausted key used to query models: %+v err=%v", models, err)
	}
	_, err = a.testCurrentUserModelRequest(ctx, user, modelRequestTestPayload{APIKeyHash: exhausted.APIKeyHash, Model: "any"})
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)
}

func TestAPIKeyCapacityAcrossCreateAndBind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	native := "unbound-at-capacity"
	remote := &apiKeyTestCPA{keys: []string{native}}
	a := newCustomAPIKeyTestApp(t, remote)
	owner := &AuthUser{ID: seedQuotaTestUser(t, a, "at-capacity"), Username: "at-capacity"}
	for i := range 19 {
		seedQuotaTestAPIKey(t, a, owner.ID, fmt.Sprintf("existing-key-%d", i))
	}
	payload := apiKeyPayload{APIKey: "last-allowed-key", Description: stringPtr("Last key")}
	last, err := a.createAPIKeyForUser(ctx, owner.ID, owner.Username, payload)
	if err != nil {
		t.Fatal(err)
	}
	payload.APIKey = "blocked-create-key"
	_, err = a.createAPIKeyForUser(ctx, owner.ID, owner.Username, payload)
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)

	keyToBind := "blocked-bind-key"
	_, err = a.bindUserAPIKey(ctx, owner.ID, userAPIKeyBindPayload{APIKey: &keyToBind, Description: "blocked"})
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)
	claim := unboundAPIKeyBindPayload{UserID: owner.ID, Description: "Existing CPA key"}
	err = a.bindUnboundAPIKey(ctx, hashAPIKey(native), claim)
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)
	keys, _ := remote.snapshot()
	if !slices.Contains(keys, native) || slices.Contains(keys, payload.APIKey) {
		t.Fatalf("rejected ownership changes altered CPA keys: %v", keys)
	}

	seedQuotaTestAPIKey(t, a, owner.ID, "legacy-extra-key")
	if _, err := a.updateCurrentUserAPIKey(ctx, owner, last.APIKeyHash, apiKeyPayload{Description: stringPtr("Edited above the cap")}); err != nil {
		t.Fatalf("existing key edit above cap: %v", err)
	}
	if err := a.deleteCurrentUserAPIKey(ctx, owner, last.APIKeyHash); err != nil {
		t.Fatal(err)
	}
	err = a.bindUnboundAPIKey(ctx, hashAPIKey(native), claim)
	requireAPIKeyErrorStatus(t, err, http.StatusConflict)
	if err := a.deleteCurrentUserAPIKey(ctx, owner, hashAPIKey("legacy-extra-key")); err != nil {
		t.Fatal(err)
	}
	if err := a.bindUnboundAPIKey(ctx, hashAPIKey(native), claim); err != nil {
		t.Fatalf("bind at 19 keys: %v", err)
	}
}
