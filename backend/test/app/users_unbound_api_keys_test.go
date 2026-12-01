package apptest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnboundAPIKeysCombineDetailsSnapshotsAndExcludeRotatedBindings(t *testing.T) {
	t.Parallel()
	fullKey := "sk-unbound-real-secret-1234567890"
	unusedKey := "never-used-unbound-key"
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{keys: []string{fullKey, "bound-key", "rotated-old-key", "configured-only", unusedKey}})
	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	observedHash := hashAPIKey(fullKey)
	snapshotHash := hashAPIKey("snapshot-only")
	boundHash := hashAPIKey("bound-key")
	oldHash := hashAPIKey("rotated-old-key")
	wrongHash := hashAPIKey("unknown-payload-key")
	unseenHash := hashAPIKey("configured-only")
	add := func(hash, id, stamp, raw string) {
		t.Helper()
		res, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,api_key_hash,dedupe_key) VALUES(?,?,?,?)`, stamp, stamp, hash, id)
		if err != nil {
			t.Fatal(err)
		}
		if recID, idErr := res.LastInsertId(); idErr == nil && recID > 0 {
			_, _ = a.db.Exec(`INSERT INTO usage_record_payloads(usage_record_id, raw_json) VALUES (?, ?)`, recID, raw)
		}
	}
	add(observedHash, "detail-1", "2026-11-17T10:00:00+08:00", `{"api_key":"`+fullKey+`","authorization":"Bearer NEVER_RETURN"}`)
	add(observedHash, "detail-2", "2026-11-18T11:00:00+08:00", `{"api_key":"`+fullKey+`"}`)
	add(boundHash, "bound", "2026-11-18T12:00:00+08:00", `{}`)
	add(oldHash, "old", "2026-11-18T12:00:00+08:00", `{}`)
	add(wrongHash, "wrong-raw", "2026-11-18T12:00:00+08:00", `{"api_key":"`+fullKey+`"}`)
	add("", "unknown-key", "2026-11-18T12:00:00+08:00", `{}`)
	snapshot := func(hash string, count int, first, last string) {
		t.Helper()
		_, err := a.db.Exec(`INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,first_at,last_at,updated_at) VALUES(?,?,?,?,?,?,0,?,?,?,?,?)`, first[:10], "former-owner", hash, "openai", "gpt-test", "", "NEVER_RETURN_DESCRIPTION", count, first, last, first)
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot(observedHash, 5, "2026-10-26T01:00:00+08:00", "2026-10-26T23:00:00+08:00")
	snapshot(snapshotHash, 3, "2026-10-25T01:00:00+08:00", "2026-10-25T21:00:00+08:00")
	snapshot(oldHash, 4, "2026-10-24T01:00:00+08:00", "2026-10-24T21:00:00+08:00")
	for _, hash := range []string{boundHash, unseenHash} {
		if _, err := a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,1,NULL,'','2026-11-18','2026-11-18')`, hash); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id) VALUES('shared-quota')`); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{oldHash, boundHash} {
		if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'shared-quota')`, hash); err != nil {
			t.Fatal(err)
		}
	}
	var response struct {
		Items []unboundAPIKeySummary `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/users/unbound-api-keys", nil, cookies, &response)
	if len(response.Items) != 2 {
		t.Fatalf("items=%+v", response.Items)
	}
	byHash := map[string]unboundAPIKeySummary{}
	for _, item := range response.Items {
		byHash[item.Hash] = item
	}
	actual := byHash[observedHash]
	if actual.Requests != 7 || actual.Preview != maskSecret(&fullKey) {
		t.Fatalf("combined %+v", actual)
	}
	first, ok := parseInputTime(*actual.First)
	if !ok || first.Sub(time.Date(2026, 10, 26, 1, 0, 0, 0, appTimeLocation)).Abs() > time.Millisecond {
		t.Fatalf("first=%v", actual.First)
	}
	last, ok := parseInputTime(*actual.Last)
	if !ok || last.Sub(time.Date(2026, 11, 18, 11, 0, 0, 0, appTimeLocation)).Abs() > time.Millisecond {
		t.Fatalf("last=%v", actual.Last)
	}
	if _, ok := byHash[snapshotHash]; ok {
		t.Fatal("historical-only key appeared as current CPA key")
	}
	if _, ok := byHash[wrongHash]; ok {
		t.Fatal("historical-only mismatched raw key appeared")
	}
	unused := byHash[hashAPIKey(unusedKey)]
	if unused.Hash == "" || unused.Requests != 0 || unused.First != nil || unused.Last != nil {
		t.Fatalf("unused current key=%+v", unused)
	}
	history, err := a.unboundAPIKeyHistory(context.Background())
	if err != nil || history[snapshotHash].Requests != 3 {
		t.Fatalf("snapshot history=%v err=%v", history, err)
	}
	encoded, _ := json.Marshal(response)
	for _, secret := range []string{fullKey, "NEVER_RETURN", "NEVER_RETURN_DESCRIPTION", "former-owner"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("response leaked %s", secret)
		}
	}
	var records int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM usage_records`).Scan(&records); err != nil || records != 6 {
		t.Fatalf("read mutated records count=%d error=%v", records, err)
	}
}
func TestUnboundAPIKeysAdminOnlyAndListMethod(t *testing.T) {
	t.Parallel()
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{keys: []string{}})
	handler := a.Routes()
	admin := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "member-password", "nickname": "Member"}, admin, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "member-password"}, nil, nil)
	for _, tc := range []struct {
		method  string
		cookies []*http.Cookie
		want    int
	}{{http.MethodGet, nil, 401}, {http.MethodGet, member, 403}, {http.MethodPost, admin, 405}} {
		request := httptest.NewRequest(tc.method, "/api/users/unbound-api-keys", nil)
		for _, cookie := range tc.cookies {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("%s expected %d got %d", tc.method, tc.want, response.Code)
		}
	}
	var result struct {
		Items []unboundAPIKeySummary `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/users/unbound-api-keys", nil, admin, &result)
	if result.Items == nil || len(result.Items) != 0 {
		t.Fatal("empty response should contain []")
	}
}

func unboundAPIKeyRequest(handler http.Handler, method, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestDeleteUnboundAPIKeyRequiresAdminConfirmationAndPreservesOtherKeysAndHistory(t *testing.T) {
	t.Parallel()
	target, other := "unbound-target-secret-123456789", "unrelated-secret-123456789"
	remote := &apiKeyTestCPA{keys: []string{other, target, "bound-key", "old-bound-key"}}
	a := newCustomAPIKeyTestApp(t, remote)
	handler := a.Routes()
	admin := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "member-password", "nickname": "Member"}, admin, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "member-password"}, nil, nil)
	hash := hashAPIKey(target)
	if _, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,api_key_hash,dedupe_key) VALUES('2026-11-17','2026-11-17',?,'delete-target')`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,updated_at) VALUES('2026-10-01','former-owner',?,'openai','model','',0,'',0,'2026-11-18')`, hash); err != nil {
		t.Fatal(err)
	}
	boundHash, oldHash := hashAPIKey("bound-key"), hashAPIKey("old-bound-key")
	if _, err := a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,1,'bound-key','','2026-11-18','2026-11-18')`, boundHash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id) VALUES('delete-protected')`); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{boundHash, oldHash} {
		if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'delete-protected')`, value); err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/users/unbound-api-keys/" + hash
	for _, tc := range []struct {
		method, path string
		cookies      []*http.Cookie
		want         int
	}{
		{http.MethodDelete, path + "?confirm_hash=" + hash, nil, 401},
		{http.MethodDelete, path + "?confirm_hash=" + hash, member, 403},
		{http.MethodDelete, path, admin, 422},
		{http.MethodDelete, path + "?confirm_hash=wrong", admin, 422},
		{http.MethodGet, path, admin, 405},
		{http.MethodDelete, "/api/users/unbound-api-keys/invalid?confirm_hash=invalid", admin, 422},
	} {
		response := unboundAPIKeyRequest(handler, tc.method, tc.path, tc.cookies)
		if response.Code != tc.want {
			t.Fatalf("%s %s status=%d want=%d body=%s", tc.method, tc.path, response.Code, tc.want, response.Body.String())
		}
	}
	for _, value := range []string{boundHash, oldHash} {
		response := unboundAPIKeyRequest(handler, http.MethodDelete, "/api/users/unbound-api-keys/"+value+"?confirm_hash="+value, admin)
		if response.Code != 409 {
			t.Fatalf("protected deletion status=%d", response.Code)
		}
	}
	_, methods := remote.snapshot()
	if len(methods) != 0 {
		t.Fatalf("invalid requests touched remote: %v", methods)
	}
	response := unboundAPIKeyRequest(handler, http.MethodDelete, path+"?confirm_hash="+hash, admin)
	if response.Code != 204 {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body.String())
	}
	actual, methods := remote.snapshot()
	if !sameUnboundRemoteKeys(actual, []string{other, "bound-key", "old-bound-key"}) {
		t.Fatalf("unexpected CPA keys=%v", actual)
	}
	if strings.Join(methods, ",") != "GET,PUT,GET" {
		t.Fatalf("deletion calls=%v", methods)
	}
	for _, table := range []string{"usage_records", "usage_snapshots"} {
		var count int
		if err := a.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE api_key_hash=?`, hash).Scan(&count); err != nil || count != 1 {
			t.Fatalf("history %s count=%d err=%v", table, count, err)
		}
	}
	response = unboundAPIKeyRequest(handler, http.MethodDelete, path+"?confirm_hash="+hash, admin)
	if response.Code != 204 {
		t.Fatalf("idempotent deletion status=%d", response.Code)
	}
	_, methods = remote.snapshot()
	if strings.Join(methods, ",") != "GET,PUT,GET,GET" {
		t.Fatalf("idempotence wrote CPA: %v", methods)
	}
	listed, err := a.unboundAPIKeys(context.Background())
	if err != nil || len(listed) != 1 || listed[0].Hash != hashAPIKey(other) {
		t.Fatalf("after delete list=%+v err=%v", listed, err)
	}
}

func TestDeleteUnboundAPIKeyRechecksBindingAndRejectsAmbiguousRemoteTargets(t *testing.T) {
	t.Parallel()
	key := "newly-bound-key"
	hash := hashAPIKey(key)
	remote := &apiKeyTestCPA{keys: []string{key}}
	a := newCustomAPIKeyTestApp(t, remote)
	if _, err := a.db.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES('owner','2026-11-18','2026-11-18')`); err != nil {
		t.Fatal(err)
	}
	listed, err := a.unboundAPIKeys(context.Background())
	if err != nil || len(listed) != 1 {
		t.Fatalf("list=%v err=%v", listed, err)
	}
	if _, err := a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,1,?,'','2026-11-18','2026-11-18')`, hash, key); err != nil {
		t.Fatal(err)
	}
	requireAPIKeyErrorStatus(t, a.deleteUnboundAPIKey(context.Background(), hash), http.StatusConflict)
	_, methods := remote.snapshot()
	if strings.Join(methods, ",") != "GET" {
		t.Fatalf("bound key touched CPA=%v", methods)
	}
	duplicate := &apiKeyTestCPA{keys: []string{"dup-key", "dup-key", "other-key"}}
	other := newCustomAPIKeyTestApp(t, duplicate)
	requireAPIKeyErrorStatus(t, other.deleteUnboundAPIKey(context.Background(), hashAPIKey("dup-key")), http.StatusConflict)
	_, methods = duplicate.snapshot()
	if strings.Join(methods, ",") != "GET" {
		t.Fatalf("duplicate target was written=%v", methods)
	}
}

func TestUnboundAPIKeyCPAErrorsAndInvalidListsNeverSucceed(t *testing.T) {
	t.Parallel()
	hash := hashAPIKey("target")
	for _, payload := range []string{`null`, `{}`, `{"data":null}`, `{"api-keys":["target",7]}`, `{"api-keys":["target",""]}`, `invalid`} {
		t.Run(payload, func(t *testing.T) {
			writes := 0
			a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes++
				}
				w.Write([]byte(payload))
			})
			if _, err := a.unboundAPIKeys(context.Background()); err == nil {
				t.Fatal("invalid list appeared empty")
			}
			if err := a.deleteUnboundAPIKey(context.Background(), hash); err == nil {
				t.Fatal("invalid list falsely confirmed absence")
			}
			if writes != 0 {
				t.Fatal("invalid list caused mutation")
			}
		})
	}
	remote := &apiKeyTestCPA{keys: []string{"target"}, getStatus: 503}
	a := newCustomAPIKeyTestApp(t, remote)
	if _, err := a.unboundAPIKeys(context.Background()); err == nil {
		t.Fatal("offline CPA appeared empty")
	}
	if err := a.deleteUnboundAPIKey(context.Background(), hash); err == nil {
		t.Fatal("offline CPA falsely confirmed deletion")
	}
	remote.mu.Lock()
	remote.getStatus = 0
	remote.putStatus = 500
	remote.mu.Unlock()
	if err := a.deleteUnboundAPIKey(context.Background(), hash); err == nil {
		t.Fatal("failed PUT appeared successful")
	}
	keys, _ := remote.snapshot()
	if len(keys) != 1 || keys[0] != "target" {
		t.Fatalf("failed PUT changed mock=%v", keys)
	}
}

func TestDeleteUnboundAPIKeyVerifiesCPAStateAndAllowsIntentionalLastKeyRemoval(t *testing.T) {
	t.Parallel()
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"api-keys": []string{"target", "unrelated"}})
	})
	requireAPIKeyErrorStatus(t, a.deleteUnboundAPIKey(context.Background(), hashAPIKey("target")), http.StatusConflict)
	remote := &apiKeyTestCPA{keys: []string{"last-key"}}
	b := newCustomAPIKeyTestApp(t, remote)
	if err := b.deleteUnboundAPIKey(context.Background(), hashAPIKey("last-key")); err != nil {
		t.Fatal(err)
	}
	keys, methods := remote.snapshot()
	if keys == nil || len(keys) != 0 || strings.Join(methods, ",") != "GET,PUT,GET" {
		t.Fatalf("last key result=%v calls=%v", keys, methods)
	}
}

func TestDeleteUnboundAPIKeySerializesWithBindingTheSameKey(t *testing.T) {
	t.Parallel()
	target := "racing-unbound-key"
	remote := &apiKeyTestCPA{keys: []string{target, "unrelated"}}
	entered, resume := make(chan struct{}), make(chan struct{})
	var firstGet atomic.Bool
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && firstGet.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		remote.ServeHTTP(w, r)
	})
	deleted := make(chan error, 1)
	go func() { deleted <- a.deleteUnboundAPIKey(context.Background(), hashAPIKey(target)) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("delete did not reach fresh CPA read")
	}
	bound := make(chan error, 1)
	go func() {
		description := "racing owner"
		_, err := a.createAPIKeyForUser(context.Background(), 1, "admin", apiKeyPayload{APIKey: target, Description: &description})
		bound <- err
	}()
	select {
	case err := <-bound:
		close(resume)
		t.Fatalf("binding bypassed deletion's usage lock: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(resume)
	for name, done := range map[string]<-chan error{"delete": deleted, "bind": bound} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s failed: %v", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s deadlocked", name)
		}
	}
	keys, _ := remote.snapshot()
	if !sameUnboundRemoteKeys(keys, []string{target, "unrelated"}) {
		t.Fatalf("newly bound key disappeared: %v", keys)
	}
	if err := a.deleteUnboundAPIKey(context.Background(), hashAPIKey(target)); err == nil {
		t.Fatal("a later delete removed the newly bound key")
	}
}

func TestBindUnboundAPIKeyOnlyChangesFutureOwnersAndPreservesQuotaAndHistoricalCharges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	native := "bind-native-secret-123456789"
	remote := &apiKeyTestCPA{keys: []string{native, "unrelated"}}
	a := newCustomAPIKeyTestApp(t, remote)
	handler := a.Routes()
	admin := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "target", "password": "member-password", "nickname": "Target"}, admin, nil)
	owner, err := a.userByUsername(ctx, "target")
	if err != nil {
		t.Fatal(err)
	}
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabled := true
	ownerPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "target-plan",
		Name:                 "Target Plan",
		Enabled:              &enabled,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          50,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: owner.ID, FixedBalanceUSD: 50}},
	})
	if err != nil {
		t.Fatal(err)
	}
	seedQuotaTestPrice(t, a, "openai", "bind-model", 1)
	old, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+native+`","provider":"openai","model":"bind-model","request_id":"before-bind","input_tokens":1000000,"total_tokens":1000000}`))
	if err != nil || !created {
		t.Fatalf("historical save created=%v err=%v", created, err)
	}
	hash := hashAPIKey(native)
	if _, err := a.db.Exec(`UPDATE usage_records SET created_at='2020-01-01',timestamp='2020-01-01',usage_username='former-owner',api_key_description='historical-name' WHERE id=?`, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,cost_usd,updated_at) VALUES('2020-01-01','snapshot-owner',?,'openai','bind-model','',0,'snapshot-name',3,7.5,'2026-11-18')`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id,limit_usd,used_usd,started_at) VALUES('preserved-bind-quota',20,2,'2020-01-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'preserved-bind-quota')`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quota_charges(dedupe_key,quota_id,amount_usd,unpriced,created_at) VALUES('already-paid','preserved-bind-quota',2,0,'2020-01-01')`); err != nil {
		t.Fatal(err)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users/unbound-api-keys/"+hash+"/bind", map[string]any{"user_id": owner.ID, "description": " new description "}, admin, nil)
	bound, err := a.getAPIKey(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if bound.UserID != owner.ID || bound.Description != "new description" || bound.APIKey == nil || *bound.APIKey != native || bound.Quota.LimitUSD == nil || *bound.Quota.LimitUSD != 20 || bound.Quota.UsedUSD != 2 || bound.Quota.StartedAt == nil || bound.Quota.StartedAt.In(appTimeLocation).Format("2006-01-02") != "2020-01-01" {
		t.Fatalf("binding/old quota changed: %+v", bound)
	}
	var historicalOwner, historicalDescription string
	if err := a.db.QueryRow(`SELECT usage_username,api_key_description FROM usage_records WHERE id=?`, old.ID).Scan(&historicalOwner, &historicalDescription); err != nil || historicalOwner != "former-owner" || historicalDescription != "historical-name" {
		t.Fatalf("historical owner=%q description=%q err=%v", historicalOwner, historicalDescription, err)
	}
	var snapshotOwner, snapshotDesc string
	var snapshotReqs int
	var snapshotCost float64
	if err := a.db.QueryRow(`SELECT usage_username,api_key_description,requests,cost_usd FROM usage_snapshots WHERE api_key_hash=?`, hash).Scan(&snapshotOwner, &snapshotDesc, &snapshotReqs, &snapshotCost); err != nil || snapshotOwner != "snapshot-owner" || snapshotDesc != "snapshot-name" || snapshotReqs != 3 || snapshotCost != 7.5 {
		t.Fatalf("snapshot changed owner=%q desc=%q reqs=%d cost=%v err=%v", snapshotOwner, snapshotDesc, snapshotReqs, snapshotCost, err)
	}
	planBefore, err := a.getPlanRow(ctx, ownerPlan.ID)
	if err != nil || len(planBefore.Members) != 1 || planBefore.Members[0].UsedUSD != 0 {
		t.Fatalf("binding recharged plan=%+v err=%v", planBefore, err)
	}
	for table, want := range map[string]int{"plan_charges": 0, "api_key_quota_charges": 1} {
		var count int
		if err := a.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != want {
			t.Fatalf("binding changed charges %s=%d err=%v", table, count, err)
		}
	}
	listed, err := a.unboundAPIKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range listed {
		if item.Hash == hash {
			t.Fatal("bound key remained in unbound list")
		}
	}
	_, methods := remote.snapshot()
	for _, method := range methods {
		if method != http.MethodGet {
			t.Fatalf("binding rewrote existing CPA key list: %v", methods)
		}
	}
	future, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+native+`","provider":"openai","model":"bind-model","request_id":"after-bind","input_tokens":1000000,"total_tokens":1000000}`))
	if err != nil || !created {
		t.Fatalf("future save created=%v err=%v", created, err)
	}
	if future.UsageUsername == nil || *future.UsageUsername != "target" || future.APIKeyDescription == nil || *future.APIKeyDescription != "new description" {
		t.Fatalf("new owner snapshot=%+v", future)
	}
	planAfter, err := a.getPlanRow(ctx, ownerPlan.ID)
	if err != nil || len(planAfter.Members) != 1 || planAfter.Members[0].UsedUSD != 1 {
		t.Fatalf("future plan charge=%+v err=%v", planAfter, err)
	}
	quota, err := a.apiKeyQuotaStatus(ctx, hash)
	if err != nil || quota.UsedUSD != 3 || quota.LimitUSD == nil || *quota.LimitUSD != 20 {
		t.Fatalf("future key charge=%+v err=%v", quota, err)
	}
}

func TestBindUnboundAPIKeyEndpointPermissionsValidationAndNoPlaintextResponse(t *testing.T) {
	t.Parallel()
	native := "never-send-native-secret-to-browser"
	remote := &apiKeyTestCPA{keys: []string{native, "bound", "old-bound"}}
	a := newCustomAPIKeyTestApp(t, remote)
	handler := a.Routes()
	admin := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "member-password", "nickname": "Member"}, admin, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "member-password"}, nil, nil)
	path := "/api/users/unbound-api-keys/" + hashAPIKey(native) + "/bind"
	for _, tc := range []struct {
		path    string
		cookies []*http.Cookie
		payload map[string]any
		want    int
	}{
		{path, nil, map[string]any{"user_id": 2, "description": "work"}, 401},
		{path, member, map[string]any{"user_id": 2, "description": "work"}, 403},
		{path, admin, map[string]any{"user_id": 0, "description": "work"}, 422},
		{path, admin, map[string]any{"user_id": 2, "description": " "}, 422},
		{path, admin, map[string]any{"user_id": 99999, "description": "work"}, 404},
		{"/api/users/unbound-api-keys/invalid/bind", admin, map[string]any{"user_id": 2, "description": "work"}, 422},
	} {
		response := credentialRecorder(handler, tc.path, tc.payload, tc.cookies)
		if response.Code != tc.want {
			t.Fatalf("POST %s status=%d want=%d body=%s", tc.path, response.Code, tc.want, response.Body.String())
		}
	}
	response := unboundAPIKeyRequest(handler, http.MethodGet, path, admin)
	if response.Code != 405 {
		t.Fatalf("GET bind status=%d", response.Code)
	}
	_, methods := remote.snapshot()
	if len(methods) != 0 {
		t.Fatalf("invalid binding touched CPA: %v", methods)
	}
	response = credentialRecorder(handler, path, map[string]any{"user_id": 2, "description": "work"}, admin)
	if response.Code != 204 || response.Body.Len() != 0 || strings.Contains(response.Body.String(), native) {
		t.Fatalf("bind response must be empty: status=%d body=%s", response.Code, response.Body.String())
	}
	response = credentialRecorder(handler, path, map[string]any{"user_id": 1, "description": "steal"}, admin)
	if response.Code != 409 {
		t.Fatalf("bound key could be reassigned status=%d", response.Code)
	}
	bound, err := a.getAPIKey(context.Background(), hashAPIKey(native))
	if err != nil || bound.UserID != 2 {
		t.Fatalf("binding changed owner=%+v err=%v", bound, err)
	}
	boundHash, oldHash := hashAPIKey("bound"), hashAPIKey("old-bound")
	if _, err := a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,1,'bound','','2026-11-18','2026-11-18')`, boundHash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id) VALUES('protected-bind')`); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{boundHash, oldHash} {
		if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'protected-bind')`, value); err != nil {
			t.Fatal(err)
		}
		response = credentialRecorder(handler, "/api/users/unbound-api-keys/"+value+"/bind", map[string]any{"user_id": 2, "description": "steal"}, admin)
		if response.Code != 409 {
			t.Fatalf("protected bind status=%d", response.Code)
		}
	}
}

func TestBindUnboundAPIKeyRejectsUnavailableMissingDuplicateAndIneligibleTargets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		keys      []string
		getStatus int
		want      int
	}{
		{"missing", []string{"unrelated"}, 0, 404},
		{"duplicate", []string{"target", "target"}, 0, 409},
		{"CPA unavailable", []string{"target"}, 503, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := &apiKeyTestCPA{keys: tc.keys, getStatus: tc.getStatus}
			a := newCustomAPIKeyTestApp(t, remote)
			id := seedQuotaTestUser(t, a, "owner")
			requireAPIKeyErrorStatus(t, a.bindUnboundAPIKey(ctx, hashAPIKey("target"), unboundAPIKeyBindPayload{UserID: id, Description: "work"}), tc.want)
			if _, err := a.getAPIKey(ctx, hashAPIKey("target")); err == nil {
				t.Fatal("failed lookup created binding")
			}
			_, methods := remote.snapshot()
			if strings.Join(methods, ",") != "GET" {
				t.Fatalf("failed lookup mutated CPA %v", methods)
			}
		})
	}
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	if err := a.bindUnboundAPIKey(ctx, hashAPIKey("target"), unboundAPIKeyBindPayload{UserID: 1, Description: "work"}); err == nil {
		t.Fatal("malformed current CPA list allowed bind")
	}
	remote := &apiKeyTestCPA{keys: []string{"target"}}
	b := newCustomAPIKeyTestApp(t, remote)
	disabledID := seedQuotaTestUser(t, b, "disabled")
	if _, err := b.db.Exec(`UPDATE users SET disabled_at='2026-11-18' WHERE id=?`, disabledID); err != nil {
		t.Fatal(err)
	}
	if err := b.bindUnboundAPIKey(ctx, hashAPIKey("target"), unboundAPIKeyBindPayload{UserID: disabledID, Description: "work"}); err == nil {
		t.Fatalf("disabled user %d bound key", disabledID)
	}
	_, methods := remote.snapshot()
	if len(methods) != 0 {
		t.Fatalf("ineligible user touched CPA %v", methods)
	}
}

func TestBindUnboundAPIKeyPreservesExhaustedLimitAndRollsBackFailedRemotePause(t *testing.T) {
	t.Parallel()
	for _, failPause := range []bool{false, true} {
		t.Run(strconv.FormatBool(failPause), func(t *testing.T) {
			remote := &apiKeyTestCPA{keys: []string{"target", "unrelated"}}
			if failPause {
				remote.putStatus = 500
			}
			a := newCustomAPIKeyTestApp(t, remote)
			id := seedQuotaTestUser(t, a, "owner")
			hash := hashAPIKey("target")
			if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id,limit_usd,used_usd,started_at) VALUES('retained-limit',1,1,'2020-01-01')`); err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'retained-limit')`, hash); err != nil {
				t.Fatal(err)
			}
			err := a.bindUnboundAPIKey(context.Background(), hash, unboundAPIKeyBindPayload{UserID: id, Description: "work"})
			if failPause {
				if err == nil {
					t.Fatal("failed pause appeared successful")
				}
				if _, err := a.getAPIKey(context.Background(), hash); err == nil {
					t.Fatal("failed pause left binding")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				key, err := a.getAPIKey(context.Background(), hash)
				if err != nil || !key.Quota.Exhausted {
					t.Fatalf("bound exhausted key=%+v err=%v", key, err)
				}
			}
			quota, err := a.apiKeyQuotaStatus(context.Background(), hash)
			if err != nil || quota.LimitUSD == nil || *quota.LimitUSD != 1 || quota.UsedUSD != 1 {
				t.Fatalf("quota reset=%+v err=%v", quota, err)
			}
			keys, _ := remote.snapshot()
			if failPause {
				if !sameUnboundRemoteKeys(keys, []string{"target", "unrelated"}) {
					t.Fatalf("failed pause changed CPA=%v", keys)
				}
			} else if !sameUnboundRemoteKeys(keys, []string{"unrelated"}) {
				t.Fatalf("exhausted bound key stayed enabled=%v", keys)
			}
		})
	}
}

func TestBindUnboundAPIKeySerializesWithDeletionInBothOrders(t *testing.T) {
	t.Parallel()
	for _, bindFirst := range []bool{true, false} {
		t.Run(strconv.FormatBool(bindFirst), func(t *testing.T) {
			native := "race-unbound-native-key"
			remote := &apiKeyTestCPA{keys: []string{native, "unrelated"}}
			entered, resume := make(chan struct{}), make(chan struct{})
			var firstGet atomic.Bool
			a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && firstGet.CompareAndSwap(false, true) {
					close(entered)
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				}
				remote.ServeHTTP(w, r)
			})
			bind := func() error {
				return a.bindUnboundAPIKey(context.Background(), hashAPIKey(native), unboundAPIKeyBindPayload{UserID: 1, Description: "racing owner"})
			}
			remove := func() error { return a.deleteUnboundAPIKey(context.Background(), hashAPIKey(native)) }
			first, second := remove, bind
			if bindFirst {
				first, second = bind, remove
			}
			firstDone, secondDone := make(chan error, 1), make(chan error, 1)
			go func() { firstDone <- first() }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("first operation did not reach native list")
			}
			go func() { secondDone <- second() }()
			select {
			case err := <-secondDone:
				close(resume)
				t.Fatalf("second operation bypassed lifecycle lock: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			close(resume)
			select {
			case err := <-firstDone:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("first operation deadlocked")
			}
			var err error
			select {
			case err = <-secondDone:
			case <-time.After(2 * time.Second):
				t.Fatal("second operation deadlocked")
			}
			want := 404
			if bindFirst {
				want = 409
			}
			requireAPIKeyErrorStatus(t, err, want)
			keys, _ := remote.snapshot()
			if bindFirst {
				if !sameUnboundRemoteKeys(keys, []string{native, "unrelated"}) {
					t.Fatalf("bound key was removed=%v", keys)
				}
				if _, err := a.getAPIKey(context.Background(), hashAPIKey(native)); err != nil {
					t.Fatal(err)
				}
			} else {
				if !sameUnboundRemoteKeys(keys, []string{"unrelated"}) {
					t.Fatalf("deleted key was recreated=%v", keys)
				}
				if _, err := a.getAPIKey(context.Background(), hashAPIKey(native)); err == nil {
					t.Fatal("deleted native key acquired binding")
				}
			}
		})
	}
}
