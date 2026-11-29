package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUsageRetentionSettingsPersistAndRejectInvalidUpdates(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	handler := app.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "test-password", "nickname": "Administrator",
	}, nil, nil)
	var settings struct {
		Days int    `json:"usage_retention_days"`
		Time string `json:"usage_snapshot_time"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/settings", nil, cookies, &settings)
	if settings.Days != 7 || settings.Time != "02:00" {
		t.Fatalf("defaults = %+v, want 7 days at 02:00", settings)
	}
	for _, days := range []int{7, 14, 30} {
		requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{
			"usage_retention_days": days, "usage_snapshot_time": "23:59",
		}, cookies, nil)
		requestJSONForPricingTest(t, handler, http.MethodGet, "/api/settings", nil, cookies, &settings)
		if settings.Days != days || settings.Time != "23:59" {
			t.Fatalf("saved settings = %+v, want %d days at 23:59", settings, days)
		}
	}
	for _, payload := range []map[string]any{
		{"usage_retention_days": 0}, {"usage_retention_days": 1}, {"usage_retention_days": 3}, {"usage_retention_days": 8},
		{"usage_snapshot_time": ""}, {"usage_snapshot_time": "2:00"}, {"usage_snapshot_time": "24:00"},
		{"usage_snapshot_time": "02:60"}, {"usage_snapshot_time": "02:00:00"}, {"usage_snapshot_time": " 02:00"},
		{"usage_retention_days": 14, "usage_snapshot_time": "invalid"},
	} {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		for _, cookie := range cookies {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("payload %v: status = %d, want 422", payload, response.Code)
		}
	}
	// Invalid or unrelated partial updates must not reset persisted retention settings.
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{"batch_size": 200}, cookies, nil)
	persisted, err := app.loadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if persisted.UsageRetentionDays != 30 || persisted.UsageSnapshotTime != "23:59" || persisted.Collector.BatchSize != 200 {
		t.Fatalf("unexpected persisted settings: days=%d time=%s batch=%d", persisted.UsageRetentionDays, persisted.UsageSnapshotTime, persisted.Collector.BatchSize)
	}
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{"usage_snapshot_time": "00:00"}, cookies, &settings)
	if settings.Days != 30 || settings.Time != "00:00" {
		t.Fatalf("midnight partial update = %+v, want 30 days at 00:00", settings)
	}
}
