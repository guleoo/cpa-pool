package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func providersTestApp(t *testing.T, remote http.HandlerFunc) (http.Handler, []*http.Cookie) {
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
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{"cliaproxy_url": server.URL, "management_key": "provider-management-secret", "collector_enabled": false}, cookies, nil)
	return handler, cookies
}
func providersRequest(handler http.Handler, method, path string, payload any, cookies []*http.Cookie) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	return rec
}
func TestProvidersCRUDPermissionsLatestMergeAndErrors(t *testing.T) {
	var mu sync.Mutex
	config := map[string]any{"codex-api-key": []any{map[string]any{"api-key": "key-one", "base-url": "https://test.invalid", "priority": float64(1), "future": "keep", "models": []any{map[string]any{"name": "model", "alias": "old", "future": "initial"}}}}}
	writes := 0
	handler, cookies := providersTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer provider-management-secret" {
			t.Error("Missing CPA authentication")
		}
		switch {
		case r.URL.Path == "/v0/management/config":
			json.NewEncoder(w).Encode(config)
		case r.Method == http.MethodPut && r.URL.Path == "/v0/management/codex-api-key":
			var next []any
			if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
				t.Error(err)
			}
			config["codex-api-key"] = next
			writes++
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			w.WriteHeader(503)
			w.Write([]byte("provider-management-secret"))
		}
	})
	if r := providersRequest(handler, http.MethodGet, "/api/providers", nil, nil); r.Code != 401 {
		t.Fatalf("Anonymous status=%d", r.Code)
	}
	var rows []providerRow
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/providers", nil, cookies, &rows)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	id := rows[0].ID
	// Another administrator updates unrelated settings and unknown nested fields.
	original := rows[0].Config
	mu.Lock()
	item := config["codex-api-key"].([]any)[0].(map[string]any)
	item["future"] = "changed-remotely"
	item["models"].([]any)[0].(map[string]any)["future"] = "new-remote"
	mu.Unlock()
	update := map[string]any{"config": map[string]any{"priority": 3, "models": []any{map[string]any{"name": "model", "alias": "new", "future": "initial"}}}, "original": original}
	r := providersRequest(handler, http.MethodPut, "/api/providers/codex/"+id, update, cookies)
	if r.Code != 200 {
		t.Fatalf("Update: %d %s", r.Code, r.Body.String())
	}
	mu.Lock()
	item = config["codex-api-key"].([]any)[0].(map[string]any)
	if item["future"] != "changed-remotely" || item["models"].([]any)[0].(map[string]any)["future"] != "new-remote" {
		t.Fatalf("Lost unknown fields: %v", item)
	}
	mu.Unlock()
	r = providersRequest(handler, http.MethodPost, "/api/providers/codex", map[string]any{"config": map[string]any{"api-key": "key-two"}}, cookies)
	if r.Code != 200 {
		t.Fatalf("Create: %d %s", r.Code, r.Body.String())
	}
	// Concurrent edits to different records must survive the read-modify-write cycle.
	var wg sync.WaitGroup
	for _, entry := range []struct {
		id string
		p  int
	}{{id, 7}, {providerIdentity("codex", providerRecord{"api-key": "key-two"}), 9}} {
		wg.Add(1)
		go func(id string, p int) {
			defer wg.Done()
			res := providersRequest(handler, http.MethodPut, "/api/providers/codex/"+id, map[string]any{"config": map[string]any{"priority": p}}, cookies)
			if res.Code != 200 {
				t.Errorf("Concurrent write: %s", res.Body.String())
			}
		}(entry.id, entry.p)
	}
	wg.Wait()
	mu.Lock()
	items := config["codex-api-key"].([]any)
	if items[0].(map[string]any)["priority"] != float64(7) || items[1].(map[string]any)["priority"] != float64(9) {
		t.Errorf("Concurrent updates lost: %v", items)
	}
	mu.Unlock()
	r = providersRequest(handler, http.MethodDelete, "/api/providers/codex/"+id, nil, cookies)
	if r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	r = providersRequest(handler, http.MethodGet, "/api/providers/recent", nil, cookies)
	if r.Code != 502 || strings.Contains(r.Body.String(), "provider-management-secret") {
		t.Fatalf("Unsafe error: %d %s", r.Code, r.Body.String())
	}
	if writes != 5 {
		t.Fatalf("Writes=%d", writes)
	}
}
func TestProvidersProbeUsesCPAAndDoesNotExposeResponseSecrets(t *testing.T) {
	calls := 0
	handler, cookies := providersTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/api-call" {
			t.Errorf("Path=%s", r.URL.Path)
		}
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		if p["url"] != "https://upstream.invalid/v1/models" || p["authIndex"] != "idx" {
			t.Errorf("Probe=%v", p)
		}
		calls++
		if calls == 1 {
			json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"data":[{"id":"m1"}]}`})
		} else {
			json.NewEncoder(w).Encode(map[string]any{"status_code": 401, "body": "upstream-secret"})
		}
	})
	payload := map[string]any{"config": map[string]any{"api-key": "secret", "auth-index": "idx", "base-url": "https://upstream.invalid"}}
	r := providersRequest(handler, http.MethodPost, "/api/providers/codex/probe", payload, cookies)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "m1") {
		t.Fatalf("Probe: %d %s", r.Code, r.Body.String())
	}
	r = providersRequest(handler, http.MethodPost, "/api/providers/codex/probe", payload, cookies)
	if r.Code != 502 || strings.Contains(r.Body.String(), "upstream-secret") {
		t.Fatalf("Probe error: %s", r.Body.String())
	}
}

func TestProvidersProbeProviderProtocolsAndHeaders(t *testing.T) {
	for _, tc := range []struct{ kind, base, want, header, value string }{
		{"gemini", "https://google.invalid", "https://google.invalid/v1beta/models", "x-goog-api-key", "key"},
		{"interactions", "https://google.invalid/v1beta", "https://google.invalid/v1beta/models", "x-goog-api-key", "key"},
		{"claude", "https://api.anthropic.com", "https://api.anthropic.com/v1/models", "x-api-key", "key"},
		{"claude", "https://gateway.invalid/v1", "https://gateway.invalid/v1/models", "Authorization", "Bearer key"},
		{"codex", "https://codex.invalid", "https://codex.invalid/v1/models", "Authorization", "Bearer key"},
		{"xai", "https://api.x.ai/v1", "https://api.x.ai/v1/models", "Authorization", "Bearer key"},
		{"meta", "https://api.meta.ai/v1", "https://api.meta.ai/v1/models", "Authorization", "Bearer key"},
		{"vertex", "https://vertex.invalid/v1", "https://vertex.invalid/v1/models", "Authorization", "Bearer key"},
		{"openai", "https://openai.invalid/api", "https://openai.invalid/api/models", "Authorization", "Bearer key"},
	} {
		t.Run(tc.kind+tc.base, func(t *testing.T) {
			config := providerRecord{"base-url": tc.base, "api-key": "key"}
			if tc.kind == "openai" {
				config["api-key-entries"] = []any{map[string]any{"api-key": "key"}}
			}
			request, err := providerProbeRequest(tc.kind, providerProbePayload{Config: config})
			if err != nil {
				t.Fatal(err)
			}
			headers := request["header"].(map[string]string)
			if request["url"] != tc.want || headers[tc.header] != tc.value {
				t.Fatalf("Request=%v", request)
			}
		})
	}
	request, err := providerProbeRequest("openai", providerProbePayload{Config: providerRecord{"base-url": "https://openai.invalid/v1", "auth-index": "parent-only"}})
	if err != nil {
		t.Fatal(err)
	}
	if request["header"].(map[string]string)["Authorization"] != "" || request["authIndex"] != nil {
		t.Fatalf("Keyless provider must not synthesize auth: %v", request)
	}
	for _, kind := range []string{"codex", "xai"} {
		request, err := providerProbeRequest(kind, providerProbePayload{Config: providerRecord{"base-url": "https://test.invalid/v1/models", "api-key": "key"}, Model: "model", Test: true})
		if err != nil || request["url"] != "https://test.invalid/v1/responses" || request["method"] != "POST" {
			t.Fatalf("%s POST=%v err=%v", kind, request, err)
		}
	}
}
func TestProvidersProbePaginationVertexFallbackAndOwnerCannotManage(t *testing.T) {
	paths := []string{}
	handler, cookies := providersTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		target := request["url"].(string)
		paths = append(paths, target)
		var status = 200
		var upstream any
		switch target {
		case "https://google.invalid/v1beta/models":
			upstream = map[string]any{"models": []any{map[string]string{"name": "models/a"}}, "nextPageToken": "second"}
		case "https://google.invalid/v1beta/models?pageToken=second":
			upstream = map[string]any{"models": []any{map[string]string{"name": "models/b"}}}
		case "https://vertex.invalid/v1/models":
			status = 404
		case "https://vertex.invalid/models":
			upstream = map[string]any{"data": []any{map[string]string{"id": "v"}}}
		default:
			t.Errorf("Unexpected target=%s", target)
		}
		json.NewEncoder(w).Encode(map[string]any{"status_code": status, "body": upstream})
	})
	for _, kind := range []string{"gemini", "vertex"} {
		base := "https://google.invalid"
		if kind == "vertex" {
			base = "https://vertex.invalid"
		}
		r := providersRequest(handler, http.MethodPost, "/api/providers/"+kind+"/probe", map[string]any{"config": map[string]any{"base-url": base, "api-key": "key"}}, cookies)
		if r.Code != 200 {
			t.Fatalf("%s: %d %s", kind, r.Code, r.Body.String())
		}
		if kind == "gemini" && (!strings.Contains(r.Body.String(), `"a"`) || !strings.Contains(r.Body.String(), `"b"`)) {
			t.Fatal(r.Body.String())
		}
	}
	if len(paths) != 4 {
		t.Fatalf("requests=%v", paths)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "normal-owner", "password": "owner-password", "nickname": "Owner", "is_admin": false}, cookies, nil)
	ownerCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "normal-owner", "password": "owner-password"}, nil, nil)
	for _, path := range []string{"/api/providers", "/api/providers/recent"} {
		r := providersRequest(handler, http.MethodGet, path, nil, ownerCookies)
		if r.Code != 403 {
			t.Fatalf("Nonadmin %s status=%d body=%s", path, r.Code, r.Body.String())
		}
	}
}
