package apptest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	backendApp "cpa-pool/backend/internal/app"
)

func TestNavigationSettingsPersistCPAEntryText(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	app, err := backendApp.NewWithOptions(context.Background(), backendApp.NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	handler := app.Routes()
	cookies := requestJSON(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "test-password", "nickname": "Administrator",
	}, nil, nil)

	var settings struct {
		CPAEntryURL string `json:"cpa_entry_url"`
	}
	requestJSON(t, handler, http.MethodGet, "/api/settings", nil, cookies, &settings)
	if settings.CPAEntryURL != "" {
		t.Fatalf("navigation defaults = %+v, want no CPA entry URL", settings)
	}
	requestJSON(t, handler, http.MethodGet, "/api/settings/ui", nil, cookies, &settings)
	if settings.CPAEntryURL != "" {
		t.Fatalf("ui settings defaults = %+v, want no CPA entry URL", settings)
	}

	requestJSON(t, handler, http.MethodPut, "/api/settings", map[string]any{
		"cpa_entry_url": "https://cpa.example.com/management.html/",
	}, cookies, nil)
	requestJSON(t, handler, http.MethodGet, "/api/settings/ui", nil, cookies, &settings)
	if settings.CPAEntryURL != "https://cpa.example.com/management.html/" {
		t.Fatalf("saved ui settings = %+v, want unchanged CPA entry text", settings)
	}

	// Partial updates keep the stored navigation settings untouched.
	requestJSON(t, handler, http.MethodPut, "/api/settings", map[string]any{"batch_size": 150}, cookies, nil)
	requestJSON(t, handler, http.MethodGet, "/api/settings/ui", nil, cookies, &settings)
	if settings.CPAEntryURL != "https://cpa.example.com/management.html/" {
		t.Fatalf("partial update reset navigation settings: %+v", settings)
	}

	for _, value := range []string{
		"plain text", "/cpa/management.html", "https://cpa.example.com/cpa/",
		"https://cpa.example.com/#/dashboard", "https://cpa.example.com/?redirect=/",
		"  unchanged text  ",
	} {
		requestJSON(t, handler, http.MethodPut, "/api/settings", map[string]any{"cpa_entry_url": value}, cookies, &settings)
		if settings.CPAEntryURL != value {
			t.Fatalf("save changed entry text: got %q want %q", settings.CPAEntryURL, value)
		}
		requestJSON(t, handler, http.MethodGet, "/api/settings/ui", nil, cookies, &settings)
		if settings.CPAEntryURL != value {
			t.Fatalf("load changed entry text: got %q want %q", settings.CPAEntryURL, value)
		}
	}

	requestJSON(t, handler, http.MethodPut, "/api/settings", map[string]any{
		"cpa_entry_url": "",
	}, cookies, &settings)
	if settings.CPAEntryURL != "" {
		t.Fatalf("cleared navigation settings = %+v, want no CPA entry URL", settings)
	}

	requestJSON(t, handler, http.MethodPost, "/api/users", map[string]any{
		"username": "member",
		"password": "member-password",
		"nickname": "Member",
		"is_admin": false,
	}, cookies, nil)
	memberCookies := requestJSON(t, handler, http.MethodPost, "/api/auth/login", map[string]any{
		"username": "member",
		"password": "member-password",
	}, nil, nil)
	requestJSONExpectStatus(t, handler, http.MethodGet, "/api/settings/ui", nil, memberCookies, http.StatusForbidden)
	requestJSONExpectStatus(t, handler, http.MethodGet, "/api/settings/ui", nil, nil, http.StatusUnauthorized)
}

func TestCPAVersionCollectedForAdminOnly(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	cpaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-CPA-VERSION", "8.1.4")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usage-statistics-enabled":true}`))
	}))
	defer cpaServer.Close()

	app, err := backendApp.NewWithOptions(context.Background(), backendApp.NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	handler := app.Routes()
	adminCookies := requestJSON(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "test-password", "nickname": "Administrator",
	}, nil, nil)

	requestJSON(t, handler, http.MethodPut, "/api/settings", map[string]any{
		"cliaproxy_url":  cpaServer.URL,
		"management_key": "test-mgmt-key",
	}, adminCookies, nil)

	var status struct {
		CPAVersion string `json:"cpa_version"`
	}
	requestJSON(t, handler, http.MethodGet, "/api/collector/status", nil, adminCookies, &status)
	if status.CPAVersion != "8.1.4" {
		t.Fatalf("collector status cpa_version = %q, want %q", status.CPAVersion, "8.1.4")
	}

	var uiSettings struct {
		CPAVersion string `json:"cpa_version"`
	}
	requestJSON(t, handler, http.MethodGet, "/api/settings/ui", nil, adminCookies, &uiSettings)
	if uiSettings.CPAVersion != "8.1.4" {
		t.Fatalf("ui settings cpa_version = %q, want %q", uiSettings.CPAVersion, "8.1.4")
	}

	requestJSON(t, handler, http.MethodPost, "/api/users", map[string]any{
		"username": "member",
		"password": "member-password",
		"nickname": "Member",
		"is_admin": false,
	}, adminCookies, nil)
	memberCookies := requestJSON(t, handler, http.MethodPost, "/api/auth/login", map[string]any{
		"username": "member",
		"password": "member-password",
	}, nil, nil)
	requestJSONExpectStatus(t, handler, http.MethodGet, "/api/collector/status", nil, memberCookies, http.StatusForbidden)
	requestJSONExpectStatus(t, handler, http.MethodGet, "/api/settings/ui", nil, memberCookies, http.StatusForbidden)
}
