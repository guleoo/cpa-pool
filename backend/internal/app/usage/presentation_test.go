package usage

import (
	"cpa-pool/backend/internal/app/core"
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
	now := core.DBTime(time.Now())
	if _, err := a.rt.DB.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES('other-member',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.rt.DB.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES(?,2,'other-key','other',?,?)`, core.HashAPIKey("other-key"), now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.rt.DB.Exec(`UPDATE model_prices SET fast_enabled=1, fast_input_usd_per_million=10 WHERE provider='openai'`); err != nil {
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
	read := func(page string, f UsageFilters, user core.AuthUser) response {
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
	admin := core.AuthUser{ID: 2, Username: "other-member", IsAdmin: true}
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
	prices, err := a.deps.Pricing.PriceMap(ctx)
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
	member := read("1", filters, core.AuthUser{ID: 1, Username: "snapshot-member"})
	if member.Total != 3 || member.Summary["total_records"] != float64(3) {
		t.Fatalf("member isolation=%+v", member)
	}
}

func TestUsagePresentationFieldsAreExplicitAndRespectRedaction(t *testing.T) {
	raw := `{"requested_model":"alias","resolvedModel":"real","response_model":"actual","fail_status_code":429,"fail_summary":"sk-secret123 Bearer auth-secret api_key=another-secret account@example.com","source":"account@example.com","api_key":"sk-secret123","authorization":"auth-secret","access_token":"never-export","arbitrary":{"password":"never-export"}}`
	r := core.UsageRecord{RawJSON: raw}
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
	memberSummary := member["fail_summary"].(*string)
	if memberSummary == nil || *memberSummary == "" {
		t.Fatalf("member should receive sanitized fail_summary")
	}
	for _, secret := range []string{"sk-secret123", "auth-secret", "another-secret", "account@example.com"} {
		if strings.Contains(*memberSummary, secret) {
			t.Fatalf("member fail_summary leaked %q: %q", secret, *memberSummary)
		}
	}
	invalid := usagePresentationFields(core.UsageRecord{RawJSON: `{"fail_status_code":-1,"requested_model":{"api_key":"secret"}}`}, usageRedactionOptions{})
	if invalid["requested_model"].(*string) != nil || invalid["fail_status_code"].(*int) != nil {
		t.Fatalf("invalid presentation=%v", invalid)
	}
}

func TestUsagePresentationExtractsCPAv8NestedFailWithRedaction(t *testing.T) {
	// Successful CPA v8.1.4 records carry fail: {status_code: 200, body: ""} — must NOT produce fail_status_code/fail_summary.
	okRaw := `{"failed":false,"fail":{"status_code":200,"body":""}}`
	okItem := usagePresentationFields(core.UsageRecord{RawJSON: okRaw}, usageRedactionOptions{})
	if okItem["fail_status_code"].(*int) != nil || okItem["fail_summary"].(*string) != nil {
		t.Fatalf("successful record must not expose fail fields: %+v", okItem)
	}

	// Failed CPA v8.1.4 record with nested fail.status_code + fail.body containing secrets & proxy credentials.
	failRaw := `{"failed":true,"source":"user@example.com","api_key":"sk-live-999","fail":{"status_code":502,"body":"Post \"http://proxyuser:proxypass@10.0.0.1:8080/v1\": Bearer secret-tok sk-live-999 user@example.com","code":"stream_truncated"}}`
	adminItem := usagePresentationFields(core.UsageRecord{RawJSON: failRaw}, usageRedactionOptions{})
	if adminItem["fail_status_code"].(*int) == nil || *adminItem["fail_status_code"].(*int) != 502 {
		t.Fatalf("nested fail_status_code = %v, want 502", adminItem["fail_status_code"])
	}
	summaryPtr := adminItem["fail_summary"].(*string)
	if summaryPtr == nil || *summaryPtr == "" {
		t.Fatalf("expected non-empty fail_summary from nested fail.body")
	}
	for _, secret := range []string{"proxyuser:proxypass", "secret-tok", "sk-live-999", "user@example.com"} {
		if strings.Contains(*summaryPtr, secret) {
			t.Fatalf("leaked secret %q in fail_summary %q", secret, *summaryPtr)
		}
	}

	// Non-admin can also see fail_status_code and sanitized fail_summary without leaking secrets.
	memberItem := usagePresentationFields(core.UsageRecord{RawJSON: failRaw}, usageRedactionOptions{MaskSource: true, MaskAuthIndex: true})
	if memberItem["fail_status_code"].(*int) == nil || *memberItem["fail_status_code"].(*int) != 502 {
		t.Fatalf("member fail_status_code = %v, want 502", memberItem["fail_status_code"])
	}
	memberSummaryPtr := memberItem["fail_summary"].(*string)
	if memberSummaryPtr == nil || *memberSummaryPtr == "" {
		t.Fatalf("member expected sanitized fail_summary")
	}
	for _, secret := range []string{"proxyuser:proxypass", "secret-tok", "sk-live-999", "user@example.com"} {
		if strings.Contains(*memberSummaryPtr, secret) {
			t.Fatalf("member leaked secret %q in fail_summary %q", secret, *memberSummaryPtr)
		}
	}

	// Fallback to fail.code when fail.body is empty.
	codeOnlyRaw := `{"failed":true,"fail":{"status_code":499,"body":"","code":"stream_truncated"}}`
	codeOnlyItem := usagePresentationFields(core.UsageRecord{RawJSON: codeOnlyRaw}, usageRedactionOptions{})
	if codeOnlyItem["fail_summary"].(*string) == nil || *codeOnlyItem["fail_summary"].(*string) != "stream_truncated" {
		t.Fatalf("code fallback fail_summary = %v, want stream_truncated", codeOnlyItem["fail_summary"])
	}
}

func pricingModePointer[T any](v T) *T { return &v }
