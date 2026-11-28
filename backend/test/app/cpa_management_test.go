package apptest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCPAManagementRequestUsesServerConfigurationAndProtectsErrors(t *testing.T) {
	const secret = "management-secret-must-stay-server-side"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Management-Key") != secret {
			t.Error("management authentication missing")
		}
		if r.URL.Path == "/v0/management/redirect" {
			http.Redirect(w, r, "/v0/management/failure", http.StatusFound)
			return
		}
		if r.URL.Path == "/v0/management/failure" {
			http.Error(w, `{"request_headers":{"Authorization":"`+secret+`"},"api_key":"provider-secret"}`, http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v0/management/auth-files" || r.URL.Query().Get("name") != "sample name.json" {
			t.Error("management request path or query changed")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["name"] != "fixture" {
			t.Error("JSON payload not forwarded")
		}
		w.Header().Set("X-Test", "passed")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	cfg, err := a.loadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Collector.CLIProxyURL, cfg.Collector.ManagementKey = server.URL, secret
	// No keeper configuration or background runner is required.
	if err := a.saveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	response, payload, err := a.cpaManagementRequest(context.Background(), http.MethodPost, "/v0/management/auth-files", url.Values{"name": {"sample name.json"}}, map[string]string{"name": "fixture"})
	if err != nil || response.Header.Get("X-Test") != "passed" || string(payload) != `{"ok":true}` {
		t.Fatalf("management JSON request failed: response=%v error=%v", response, err)
	}
	response, payload, err = a.cpaManagementRequest(context.Background(), http.MethodGet, "/v0/management/failure", nil, nil)
	if err == nil || response.StatusCode != http.StatusUnauthorized || payload != nil {
		t.Fatal("upstream failure must preserve status while withholding the body")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "provider-secret") {
		t.Fatal("upstream credentials leaked into error")
	}
	response, _, err = a.cpaManagementRequest(context.Background(), http.MethodGet, "/v0/management/redirect", nil, nil)
	if err == nil || response.StatusCode != http.StatusFound {
		t.Fatal("management authentication must not follow redirects")
	}
	server.Close()
	_, _, err = a.cpaManagementRequest(context.Background(), http.MethodGet, "/v0/management/config", nil, nil)
	if err == nil || strings.Contains(err.Error(), server.URL) {
		t.Fatal("transport error must not expose upstream URL")
	}
}
