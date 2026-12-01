package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func credentialTestApp(t *testing.T, remote http.HandlerFunc) (*App, http.Handler, []*http.Cookie) {
	t.Helper()
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	server := httptest.NewServer(remote)
	t.Cleanup(server.Close)
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{"cliaproxy_url": server.URL, "management_key": "test-management-key", "collector_enabled": false}, cookies, nil)
	return a, handler, cookies
}
func credentialRecorder(handler http.Handler, path string, payload any, cookies []*http.Cookie) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(payload)
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, request)
	return rec
}
func TestCredentialsIdentityPermissionsAndSharedFileDelete(t *testing.T) {
	files := []map[string]any{{"name": "shared.json", "auth_index": "a", "email": "first@example.com", "provider": "codex"}, {"name": "shared.json", "auth_index": "b", "email": "second@example.com", "provider": "codex"}}
	writes := 0
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(map[string]any{"files": files})
		case http.MethodPatch:
			writes++
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["auth_index"] != "b" {
				t.Error("wrong credential identity", body)
			}
			json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case http.MethodDelete:
			writes++
			json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		}
	})
	unauth := credentialRecorder(handler, "/api/credentials/action", map[string]any{}, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth code %d", unauth.Code)
	}
	var listed struct {
		Items []credentialItem `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/credentials", nil, cookies, &listed)
	if len(listed.Items) != 2 || listed.Items[0].ID == listed.Items[1].ID {
		t.Fatalf("virtual identities collapsed: %+v", listed.Items)
	}
	target := listed.Items[1].Target()
	rejected := credentialRecorder(handler, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{target}, "action": "delete"}, cookies)
	if rejected.Code != http.StatusUnprocessableEntity || writes != 0 {
		t.Fatal("partial shared file delete allowed", rejected.Body.String())
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{target}, "action": "status", "fields": map[string]any{"disabled": true}}, cookies, nil)
	if writes != 1 {
		t.Fatal("status not applied")
	}
	files[1]["email"] = "replaced@example.com"
	rejected = credentialRecorder(handler, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{target}, "action": "status", "fields": map[string]any{"disabled": false}}, cookies)
	if rejected.Code != http.StatusUnprocessableEntity || writes != 1 {
		t.Fatal("stale target wrote")
	}
	target = credentialIdentity(files[1])
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(files[0]), target}, "action": "delete"}, cookies, nil)
	if writes != 2 {
		t.Fatalf("shared file deleted %d times", writes-1)
	}
}
func TestCredentialsQuotaUsesStoredIdentityAndParsesPercent(t *testing.T) {
	item := map[string]any{"name": "account.json", "auth_index": "exact-index", "provider": "codex", "account_id": "account-id"}
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			json.NewEncoder(w).Encode(map[string]any{"files": []any{item}})
			return
		}
		if r.URL.Path == "/v0/management/quota/fetch" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v0/management/api-call" {
			t.Error("wrong route", r.URL.Path)
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["authIndex"] != "exact-index" {
			t.Error("wrong credential identity")
		}
		if body["url"] == credentialResetCreditsURL {
			json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"available_count":0,"credits":[]}`})
			return
		}
		if body["url"] != "https://chatgpt.com/backend-api/wham/usage" {
			t.Error("wrong quota route")
		}
		json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"rate_limit":{"primary_window":{"used_percent":12.5,"reset_at":100}}}`})
	})
	var result struct {
		Items []struct {
			Value struct {
				Windows []struct {
					Remaining float64 `json:"remaining_percent"`
				} `json:"windows"`
			} `json:"value"`
		} `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "quota"}, cookies, &result)
	if len(result.Items) != 1 || len(result.Items[0].Value.Windows) != 1 || result.Items[0].Value.Windows[0].Remaining != 87.5 {
		t.Fatalf("wrong quota %+v", result)
	}
}
func TestCredentialsImportMultipartAndDuplicateProtection(t *testing.T) {
	imports := 0
	existing := false
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			files := []any{}
			if existing {
				files = append(files, map[string]any{"name": "new.json", "provider": "codex"})
			}
			json.NewEncoder(w).Encode(map[string]any{"files": files})
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
		} else {
			file.Close()
			if header.Filename != "new.json" {
				t.Error(header.Filename)
			}
		}
		imports++
		existing = true
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	payload := map[string]any{"name": "new.json", "content": map[string]string{"type": "codex", "access_token": "secret"}}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/import", payload, cookies, nil)
	rec := credentialRecorder(handler, "/api/credentials/import", payload, cookies)
	if rec.Code != http.StatusUnprocessableEntity || imports != 1 {
		t.Fatalf("duplicate protection code=%d imports=%d body=%s", rec.Code, imports, rec.Body.String())
	}
	payload["name"] = "../escape.json"
	rec = credentialRecorder(handler, "/api/credentials/import", payload, cookies)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatal("unsafe name allowed")
	}
}
func TestCredentialsUsageProjectsPricingAndAvoidsAmbiguousIdentity(t *testing.T) {
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
	})
	res, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,auth_index,provider,model,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,failed,dedupe_key,service_tier) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, "2026-11-17T00:00:00+08:00", "2026-11-17T01:00:00+08:00", "a", "openai", "gpt-5", 100, 20, 0, 0, 0, 0, 120, false, "credential-test", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if id, idErr := res.LastInsertId(); idErr == nil && id > 0 {
		_, _ = a.db.Exec(`INSERT INTO usage_record_payloads(usage_record_id, raw_json) VALUES (?, ?)`, id, `{"request_service_tier":"priority","long_payload":"`+strings.Repeat("x", 100000)+`"}`)
	}
	_, err = a.db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,cache_creation_usd_per_million,source,auto_synced,updated_at) VALUES('openai','gpt-5',1,2,0,0,'manual',0,'2026-11-17')`)
	if err != nil {
		t.Fatal(err)
	}
	items := []credentialItem{{ID: "a", AuthIndex: "a", Provider: "openai"}}
	from, err := a.credentialUsage(context.Background(), items)
	if err != nil {
		t.Fatal(err)
	}
	if from == "" || items[0].Stats.Requests != 1 || items[0].Stats.Tokens != 120 || items[0].Stats.Cost != 0.00014 {
		t.Fatalf("wrong usage %+v", items)
	}
	items = append(items, credentialItem{ID: "b", AuthIndex: "a", Provider: "openai"})
	items[0].Stats = credentialStats{}
	_, err = a.credentialUsage(context.Background(), items)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.Requests != 0 || items[1].Stats.Requests != 0 {
		t.Fatal("ambiguous identity counted")
	}
}

func TestCredentialsQuotaParsersKeepZeroAndMissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		payload string
		want    float64
		count   int
	}{
		{`{"quotaInfo":{"remainingFraction":0}}`, 0, 1},
		{`{"weekly":{"limit":100,"remaining":25}}`, 25, 1},
		{`{"five_hour":{"utilization":80}}`, 20, 1},
		{`{"userStatus":{"planStatus":{"dailyQuotaRemainingPercent":55}}}`, 55, 1},
		{`{"config":{"creditUsagePercent":30}}`, 70, 1},
		{`{}`, 0, 0},
	} {
		var raw any
		json.Unmarshal([]byte(tc.payload), &raw)
		windows := []map[string]any{}
		credentialQuotaWindows(raw, "", &windows)
		if len(windows) != tc.count {
			t.Fatalf("%s: windows=%+v", tc.payload, windows)
		}
		if tc.count > 0 && windows[0]["remaining_percent"] != tc.want {
			t.Fatalf("%s: windows=%+v", tc.payload, windows)
		}
	}
}

func TestCredentialsMemberCannotReadOrMutateAndFieldsUseRuntimeSelector(t *testing.T) {
	item := map[string]any{"name": "shared.json", "id": "virtual-member-2", "auth_index": "b", "provider": "codex"}
	writes := 0
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"files": []any{item}})
			return
		}
		writes++
		var fields map[string]any
		json.NewDecoder(r.Body).Decode(&fields)
		if fields["name"] != "virtual-member-2" || fields["note"] != "changed" || len(fields) != 2 {
			t.Errorf("wrong fields mutation %+v", fields)
		}
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "member-password", "nickname": "Member", "is_admin": false}, cookies, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "member-password"}, nil, nil)
	rec := credentialRecorder(handler, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "fields", "fields": map[string]any{"note": "changed"}}, member)
	if rec.Code != http.StatusForbidden || writes != 0 {
		t.Fatalf("member mutated credentials status=%d writes=%d", rec.Code, writes)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/credentials", nil)
	for _, cookie := range member {
		request.AddCookie(cookie)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, request)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member read credentials: %d", rec.Code)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "fields", "fields": map[string]any{"note": "changed"}}, cookies, nil)
	if writes != 1 {
		t.Fatalf("writes=%d", writes)
	}
}

// The native fields endpoint treats every key except name as metadata.
func TestCredentialConfigurationUsesCanonicalFieldsOnly(t *testing.T) {
	codexItem := map[string]any{"name": "account.json", "id": "runtime-account", "auth_index": "account-index", "provider": "codex"}
	xaiItem := map[string]any{"name": "xai.json", "id": "runtime-xai", "auth_index": "xai-index", "provider": "xai"}
	claudeItem := map[string]any{"name": "claude.json", "id": "runtime-claude", "auth_index": "claude-index", "provider": "claude"}
	var received map[string]any
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"files": []any{codexItem, xaiItem, claudeItem}})
			return
		}
		if r.Method != http.MethodPatch || r.URL.Path != "/v0/management/auth-files/fields" {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL.Path)
		}
		received = nil
		json.NewDecoder(r.Body).Decode(&received)
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	fields := map[string]any{
		"excluded_models": []any{"gpt-example"}, "priority": float64(0), "note": "Alias", "prefix": "account",
		"proxy_url": "", "websockets": false,
		"weight": nil, "disable_cooling": false, "request_retry": nil,
		"headers": map[string]any{"Old": "", "New": "value"},
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(codexItem)}, "action": "fields", "fields": fields}, cookies, nil)
	want := map[string]any{"name": "runtime-account"}
	for key, value := range fields {
		want[key] = value
	}
	if !reflect.DeepEqual(received, want) {
		t.Fatalf("fields mismatch got=%+v want=%+v", received, want)
	}

	// base_url is not a credential field and must be rejected.
	var resp struct {
		Items []struct {
			Error string `json:"error"`
		} `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(codexItem)}, "action": "fields", "fields": map[string]any{"base_url": "https://api.example.com"}}, cookies, &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error == "" {
		t.Fatalf("expected base_url to be rejected, got %+v", resp)
	}
	// using_api is only allowed for xai credentials.
	resp.Items = nil
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(codexItem)}, "action": "fields", "fields": map[string]any{"using_api": true}}, cookies, &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error == "" {
		t.Fatalf("expected using_api to be rejected for codex, got %+v", resp)
	}
	resp.Items = nil
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(xaiItem)}, "action": "fields", "fields": map[string]any{"using_api": true, "websockets": true}}, cookies, &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error != "" {
		t.Fatalf("expected using_api and websockets to succeed for xai, got %+v", resp)
	}
	// websockets is not allowed for claude credentials.
	resp.Items = nil
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(claudeItem)}, "action": "fields", "fields": map[string]any{"websockets": true}}, cookies, &resp)
	if len(resp.Items) != 1 || resp.Items[0].Error == "" {
		t.Fatalf("expected websockets to be rejected for claude, got %+v", resp)
	}
}
