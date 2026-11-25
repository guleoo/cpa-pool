package app

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUsagePresentationSummaryUsesAllFilteredDetailsAndExcludesSnapshots(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := dbTime(time.Now())
	if _, err := a.db.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES('other-member',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,2,'other-key','other',?,?)`, hashAPIKey("other-key"), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET fast_enabled=1, fast_input_usd_per_million=10 WHERE provider='openai'`); err != nil {
		t.Fatal(err)
	}
	add := func(id, key, source, at, tier string, failed bool) {
		raw, _ := json.Marshal(map[string]any{"api_key": key, "provider": "openai", "model": "snapshot-model", "timestamp": at, "request_id": id, "source": source, "input_tokens": 100, "output_tokens": 10, "reasoning_tokens": 5, "total_tokens": 110, "failed": failed, "ttft_ms": 50, "executor_type": "codex", "request_service_tier": tier, "response_service_tier": "default"})
		saveSnapshotMessage(t, a, raw)
	}
	add("archived", "sk-snapshot-one", "source-a", "2026-11-01T12:00:00+08:00", "priority", false)
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	add("a", "sk-snapshot-one", "source-a", "2026-11-17T12:00:00+08:00", "priority", false)
	add("b", "sk-snapshot-one", "source-a", "2026-11-17T12:01:00+08:00", "default", true)
	add("c", "sk-snapshot-two", "source-b", "2026-11-17T12:02:00+08:00", "default", false)
	add("other", "other-key", "source-b", "2026-11-17T12:03:00+08:00", "priority", false)
	filters := UsageFilters{Scope: "admin", Start: pricingModePointer(snapshotTestTime("2026-11-01T00:00:00+08:00")), End: pricingModePointer(snapshotTestTime("2026-11-18T00:00:00+08:00"))}
	type response struct {
		Total   int
		Items   []map[string]any
		Summary map[string]any
	}
	read := func(page string, f UsageFilters, user AuthUser) response {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/usage/records?page="+page+"&page_size=1", nil)
		if err := a.usageRecords(w, r, f, &user); err != nil {
			t.Fatal(err)
		}
		var out response
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	admin := AuthUser{ID: 2, Username: "other-member", IsAdmin: true}
	first := read("1", filters, admin)
	last := read("4", filters, admin)
	if first.Total != 4 || len(first.Items) != 1 || last.Total != 4 || len(last.Items) != 1 {
		t.Fatalf("pagination first=%+v last=%+v", first, last)
	}
	if first.Summary["total_records"] != float64(4) || first.Summary["snapshot_records"] != float64(0) || first.Summary["total_tokens"] != float64(440) || first.Summary["failed_records"] != float64(1) {
		t.Fatalf("summary=%v", first.Summary)
	}
	if first.Summary["estimated_cost_usd"] != last.Summary["estimated_cost_usd"] {
		t.Fatalf("summary depends on page")
	}
	prices, err := a.priceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	detailRecords, err := a.filteredUsageRecords(ctx, filters, "")
	if err != nil {
		t.Fatal(err)
	}
	expected := usageSummaryFromRecords(filters, detailRecords, prices)
	if first.Summary["estimated_cost_usd"] != expected["estimated_cost_usd"] {
		t.Fatalf("tier projection cost=%v, detail cost=%v", first.Summary["estimated_cost_usd"], expected["estimated_cost_usd"])
	}
	source := "source-a"
	filters.SourceKey = usageSourceKey(&source)
	filtered := read("1", filters, admin)
	if filtered.Total != 2 || filtered.Summary["total_records"] != float64(2) || filtered.Summary["failed_records"] != float64(1) {
		t.Fatalf("source filter=%+v", filtered)
	}
	filters.SourceKey = nil
	filters.Failed = pricingModePointer(true)
	filtered = read("1", filters, admin)
	if filtered.Total != 1 || filtered.Summary["failed_records"] != float64(1) {
		t.Fatalf("failed filter=%+v", filtered)
	}
	filters.Failed = nil
	filters.UserID = pricingModePointer(2)
	// A non-admin cannot use scope=admin or a different user filter to escape.
	member := read("1", filters, AuthUser{ID: 1, Username: "snapshot-member"})
	if member.Total != 3 || member.Summary["total_records"] != float64(3) {
		t.Fatalf("member isolation=%+v", member)
	}
}

func TestUsagePresentationFieldsAreExplicitAndRespectRedaction(t *testing.T) {
	raw := `{"requested_model":"alias","resolvedModel":"real","response_model":"actual","fail_status_code":429,"fail_summary":"sk-secret123 Bearer auth-secret api_key=another-secret account@example.com","source":"account@example.com","api_key":"sk-secret123","authorization":"auth-secret","access_token":"never-export","arbitrary":{"password":"never-export"}}`
	r := UsageRecord{RawJSON: raw}
	item := usagePresentationFields(r, usageRedactionOptions{})
	encoded, _ := json.Marshal(item)
	if item["requested_model"].(*string) == nil || *item["response_model"].(*string) != "actual" || *item["fail_status_code"].(*int) != 429 {
		t.Fatalf("presentation=%v", item)
	}
	for _, secret := range []string{"sk-secret123", "auth-secret", "another-secret", "account@example.com", "never-export", "access_token", "authorization", "arbitrary"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("leaked %q in %s", secret, encoded)
		}
	}
	member := usagePresentationFields(r, usageRedactionOptions{MaskSource: true, MaskAuthIndex: true})
	if member["fail_summary"].(*string) != nil {
		t.Fatalf("member diagnostic must not leak upstream account data")
	}
	invalid := usagePresentationFields(UsageRecord{RawJSON: `{"fail_status_code":-1,"requested_model":{"api_key":"secret"}}`}, usageRedactionOptions{})
	if invalid["requested_model"].(*string) != nil || invalid["fail_status_code"].(*int) != nil {
		t.Fatalf("invalid presentation=%v", invalid)
	}
}
