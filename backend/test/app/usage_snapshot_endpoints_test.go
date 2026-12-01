package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestArchivedEndpointOverviewPreservesFiltersAndWeightedStatistics(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	for i, item := range []struct {
		endpoint string
		failed   bool
		ttft     float64
	}{
		{"/v1/responses", false, 20},
		{"/v1/responses", false, 40},
		{"/v1/responses", true, 60},
		{"/v1/chat/completions", false, 80},
		{"/v1/chat/completions", true, 100},
	} {
		var message map[string]any
		if err := json.Unmarshal(snapshotMessage(fmt.Sprintf("endpoint-%d", i), "sk-snapshot-one", "openai", "2026-11-09T12:30:00+08:00", item.failed), &message); err != nil {
			t.Fatal(err)
		}
		message["endpoint"], message["ttft_ms"] = item.endpoint, item.ttft
		raw, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		saveSnapshotMessage(t, a, raw)
	}
	cfg, err := a.loadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	auth := httptest.NewRecorder()
	if err := setSessionCookie(auth, 1, cfg.SessionSecret); err != nil {
		t.Fatal(err)
	}
	call := func(endpoint string, failed bool) map[string]any {
		query := url.Values{"start": {"2026-11-09T00:00:00"}, "end": {"2026-11-10T00:00:00"}}
		if endpoint != "" {
			query.Set("endpoint", endpoint)
		}
		if failed {
			query.Set("failed", "true")
		}
		request := httptest.NewRequest(http.MethodGet, "/api/usage/overview?"+query.Encode(), nil)
		for _, cookie := range auth.Result().Cookies() {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		a.Routes().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("overview returned %d: %s", response.Code, response.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := call("", false)
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	if n := snapshotCount(t, a, "usage_records"); n != 0 {
		t.Fatalf("remaining details=%d, want0", n)
	}
	var distinctGroups int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT day, usage_username, api_key_hash, provider, model, endpoint FROM usage_snapshots)`).Scan(&distinctGroups); err != nil || distinctGroups != 2 {
		t.Fatalf("six-dimensional snapshot groups=%d err=%v, want 2", distinctGroups, err)
	}
	after := call("", false)
	for _, field := range []string{"total_records", "failed_records", "success_records", "total_tokens", "input_tokens", "output_tokens", "estimated_cost_usd", "average_ttft_ms"} {
		if after["summary"].(map[string]any)[field] != before["summary"].(map[string]any)[field] {
			t.Errorf("%s changed after archive: before=%v after=%v", field, before["summary"], after["summary"])
		}
	}
	endpoints := after["options"].(map[string]any)["endpoints"].([]any)
	if len(endpoints) != 2 || endpoints[0] != "/v1/chat/completions" || endpoints[1] != "/v1/responses" {
		t.Errorf("historical endpoint options=%v", endpoints)
	}
	for _, test := range []struct {
		endpoint                              string
		failed                                bool
		records, failures, tokens, ttft, cost float64
		distributions                         int
	}{
		{"", false, 5, 2, 550, 60, 0.0011, 2},
		{"/v1/responses", false, 3, 1, 330, 40, 0.00066, 1},
		{"/v1/chat/completions", false, 2, 1, 220, 90, 0.00044, 1},
		{"", true, 2, 2, 220, 80, 0.00044, 2},
		{"/v1/responses", true, 1, 1, 110, 60, 0.00022, 1},
	} {
		data := call(test.endpoint, test.failed)
		summary := data["summary"].(map[string]any)
		for field, want := range map[string]float64{"total_records": test.records, "failed_records": test.failures, "total_tokens": test.tokens, "average_ttft_ms": test.ttft, "estimated_cost_usd": test.cost} {
			if got := summary[field].(float64); math.Abs(got-want) > 1e-10 {
				t.Errorf("endpoint=%q failed=%v %s=%v, want%v", test.endpoint, test.failed, field, got, want)
			}
		}
		distributions := data["distributions"].(map[string]any)["endpoints"].([]any)
		if len(distributions) != test.distributions {
			t.Fatalf("endpoint=%q failed=%v distributions=%v", test.endpoint, test.failed, distributions)
		}
		var records, tokens, cost float64
		for _, raw := range distributions {
			row := raw.(map[string]any)
			if test.endpoint != "" && row["key"] != test.endpoint {
				t.Errorf("endpoint filter leaked other endpoint: %v", row)
			}
			records += row["records"].(float64)
			tokens += row["total_tokens"].(float64)
			cost += row["estimated_cost_usd"].(float64)
		}
		if records != test.records || tokens != test.tokens || math.Abs(cost-test.cost) > 1e-10 {
			t.Errorf("distribution totals=%v/%v/%v, want %v/%v/%v", records, tokens, cost, test.records, test.tokens, test.cost)
		}
	}
	// Unknown endpoint attribution remains visible, without being assigned to a
	// concrete endpoint when filtering. Upgraded five-dimensional snapshots use
	// the same empty endpoint representation as this record.
	saveSnapshotMessage(t, a, snapshotMessage("missing-endpoint", "sk-snapshot-one", "openai", "2026-11-09T12:30:00+08:00", false))
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	all := call("", false)
	unknown := float64(0)
	for _, raw := range all["distributions"].(map[string]any)["endpoints"].([]any) {
		row := raw.(map[string]any)
		if row["key"] == "unknown" {
			unknown += row["records"].(float64)
		}
	}
	if unknown != 1 || all["summary"].(map[string]any)["total_records"] != float64(6) {
		t.Errorf("unknown endpoint attribution=%v, summary=%v", unknown, all["summary"])
	}
	filtered := call("/v1/responses", false)["summary"].(map[string]any)
	if filtered["total_records"] != float64(3) || filtered["total_tokens"] != float64(330) {
		t.Errorf("unknown endpoints must not match /v1/responses: %v", filtered)
	}
}
