package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestCredentialWindowUsageRealCurrentPreviousScopesAndPrices(t *testing.T) {
	t.Parallel()
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
	})
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, appTimeLocation)
	duration := 5 * time.Hour
	start := now.Add(-2 * time.Hour)
	end := start.Add(duration)
	provider, model := "openai", "gpt-5"
	_, err := a.db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,cache_creation_usd_per_million,source,auto_synced,updated_at,fast_enabled,fast_input_usd_per_million) VALUES('openai','gpt-5',1,2,0,0,'manual',0,'2026-11-17',1,3)`)
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, index, source, model string, when time.Time, tokens int, tier string) {
		t.Helper()
		normalizedTier := usageServiceTier(fmt.Sprintf(`{"service_tier":%q}`, tier), &provider, nil)
		_, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,auth_index,source_account,provider,model,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,failed,dedupe_key,service_tier) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, dbTime(when), dbTime(when), index, source, provider, model, tokens, 0, 0, 0, 0, 0, tokens, false, id, normalizedTier)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("coverage", "index", "file.json", model, start.Add(-20*time.Hour), 0, "default")
	add("previous", "index", "file.json", model, start.Add(-time.Hour), 200, "default")
	add("current", "index", "file.json", model, start.Add(time.Hour), 100, "priority")
	add("wrong-provider", "other", "file.json", model, start.Add(time.Hour), 999, "default")
	add("wrong-file", "index", "different.json", model, start.Add(time.Hour), 999, "default")
	add("spark", "index", "file.json", "gpt-5.3-codex-spark", start.Add(time.Hour), 999, "default")
	add("current-end-exclusive", "index", "file.json", model, now, 999, "default")
	windows := []map[string]any{{"name": "five_hour", "provider_window_id": "rate_limit / primary_window", "remaining_percent": 50.0, "period_seconds": int64(duration.Seconds()), "reset_at": end.Format(time.RFC3339)}}
	if err := a.credentialWindowUsage(context.Background(), credentialItem{Provider: "codex", Name: "file.json", AuthIndex: "index"}, windows, now); err != nil {
		t.Fatal(err)
	}
	current, ok := windows[0]["current_usage"].(*credentialWindowRange)
	if !ok {
		t.Fatalf("missing usage %+v", windows)
	}
	previous := windows[0]["previous_usage"].(*credentialWindowRange)
	if !current.Matched || !previous.Matched || current.Requests != 1 || current.Tokens != 100 || math.Abs(current.Cost-.0003) > 1e-12 || previous.Requests != 1 || previous.Tokens != 200 {
		t.Fatalf("current=%+v previous=%+v", current, previous)
	}
	var charged int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM api_key_quota_charges`).Scan(&charged); err != nil {
		t.Fatal(err)
	}
	if charged != 0 {
		t.Fatal("read query charged quota")
	}
}
func TestCredentialWindowUsageIncompleteExpiredRollingAndUnknown(t *testing.T) {
	t.Parallel()
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
	})
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, appTimeLocation)
	_, err := a.db.Exec(`INSERT INTO usage_records(created_at,timestamp,auth_index,provider,model,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,failed,dedupe_key) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, dbTime(now.Add(-time.Hour)), dbTime(now.Add(-time.Hour)), "index", "openai", "gpt-5", 1, 0, 0, 0, 0, 0, 1, false, "partial")
	if err != nil {
		t.Fatal(err)
	}
	windows := []map[string]any{
		{"name": "fixed", "provider_window_id": "rate_limit / primary_window", "remaining_percent": 50.0, "period_seconds": int64(18000), "reset_at": now.Add(time.Hour).Format(time.RFC3339)},
		{"name": "expired", "provider_window_id": "rate_limit / secondary_window", "remaining_percent": 50.0, "period_seconds": int64(18000), "reset_at": now.Add(-time.Minute).Format(time.RFC3339)},
		{"name": "rolling", "provider_window_id": "rate_limit / primary_window", "remaining_percent": 50.0, "period_seconds": int64(18000), "window_mode": "rolling"},
		{"name": "unknown", "provider_window_id": "unknown", "remaining_percent": 50.0},
	}
	if err := a.credentialWindowUsage(context.Background(), credentialItem{Provider: "codex", AuthIndex: "index"}, windows, now); err != nil {
		t.Fatal(err)
	}
	if windows[0]["current_usage"].(*credentialWindowRange).Matched {
		t.Fatal("partial history incorrectly marked complete")
	}
	if _, exists := windows[1]["current_usage"]; exists {
		t.Fatal("expired cycle received forecast data")
	}
	if _, exists := windows[3]["current_usage"]; exists {
		t.Fatal("unknown duration invented cycle")
	}
	if windows[2]["current_usage"].(*credentialWindowRange).From != now.Add(-5*time.Hour).UnixMilli() {
		t.Fatal("rolling range incorrect")
	}
}
func TestCredentialQuotaMetadataUsesProviderWindowsWithoutGuessing(t *testing.T) {
	t.Parallel()
	windows := []map[string]any{}
	var payload any
	json.Unmarshal([]byte(`{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":18000,"reset_at":1794888000}},"seven_day_sonnet":{"utilization":10,"resets_at":"2026-11-24T00:00:00+08:00"}}`), &payload)
	credentialQuotaWindows(payload, "", &windows)
	if len(windows) != 2 {
		t.Fatalf("windows %+v", windows)
	}
	for _, window := range windows {
		if window["provider_window_id"] == "rate_limit / primary_window" && window["period_seconds"] != int64(18000) {
			t.Fatal("lost provider duration")
		}
		if window["provider_window_id"] == "seven_day_sonnet" && window["period_seconds"] != int64(604800) {
			t.Fatal("lost Claude scoped week")
		}
	}
	scope := credentialWindowScope(credentialItem{Provider: "claude"}, "seven_day_sonnet", nil)
	if scope["kind"] != "family" || scope["key"] != "sonnet" {
		t.Fatal(scope)
	}
	unknown := credentialWindowScope(credentialItem{Provider: "codex"}, "additional_rate_limits 1 / rate_limit / primary_window", nil)
	if unknown["complete"] != false {
		t.Fatal("unknown feature scope claimed complete")
	}
}

func TestCredentialWindowUsageIncludesVerifiedSub2EmailWithSharedInventory(t *testing.T) {
	t.Parallel()
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
	})
	ctx := context.Background()
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, appTimeLocation)
	start := now.Add(-2 * time.Hour)
	if _, err := a.db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,source,auto_synced,updated_at,fast_enabled,fast_input_usd_per_million) VALUES('openai','gpt-5',1,2,'manual',0,'2026-11-17',1,3)`); err != nil {
		t.Fatal(err)
	}
	email := "ggbo21feifei@gmail.com"
	add := func(prefix, provider, index string, at time.Time, count, tokens int, tier string) {
		t.Helper()
		normalizedTier := usageServiceTier(fmt.Sprintf(`{"migration_source":"sub2api","service_tier":%q}`, tier), &provider, nil)
		_, err := a.db.Exec(`WITH RECURSIVE n(x) AS(VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<?)
 INSERT INTO usage_records(created_at,timestamp,provider,model,source,source_account,auth,auth_index,input_tokens,total_tokens,dedupe_key,service_tier)
 SELECT ?,?,?,'gpt-5',?,'cpa','cpa',NULLIF(?,''),?,?,?||x,? FROM n`, count, dbTime(at), dbTime(at), provider, email, index, tokens, tokens, prefix, normalizedTier)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("email-coverage-", "openai", "", start.Add(-20*time.Hour), 1, 0, "default")
	add("email-previous-", "openai", "", start.Add(-time.Hour), 50, 200, "default")
	add("email-current-", "openai", "", start.Add(time.Hour), 100, 100, "priority")
	add("email-wrong-provider-", "claude", "", start.Add(time.Hour), 10, 9999, "default")
	add("email-conflicting-index-", "openai", "other-index", start.Add(time.Hour), 10, 9999, "default")
	items := []credentialItem{{ID: "one", Provider: "codex", Name: "one.json", AuthIndex: "current-index", Account: email}}
	matcher := newCredentialUsageMatcher(items)
	for i := range items {
		items[i].SetUsageMatcher(matcher)
	}
	windows := func() []map[string]any {
		return []map[string]any{{"name": "five_hour", "provider_window_id": "rate_limit / primary_window", "remaining_percent": 50.0, "period_seconds": int64(18000), "reset_at": start.Add(5 * time.Hour).Format(time.RFC3339)}}
	}
	result := windows()
	if err := a.credentialWindowUsage(ctx, items[0], result, now); err != nil {
		t.Fatal(err)
	}
	current := result[0]["current_usage"].(*credentialWindowRange)
	previous := result[0]["previous_usage"].(*credentialWindowRange)
	if !current.Matched || !previous.Matched || current.Requests != 100 || current.Tokens != 10000 || math.Abs(current.Cost-.03) > 1e-10 || previous.Requests != 50 || previous.Tokens != 10000 || math.Abs(previous.Cost-.01) > 1e-10 {
		t.Fatalf("email current=%+v previous=%+v", current, previous)
	}
	duplicate := append(items, credentialItem{ID: "second", Provider: "codex", Name: "second.json", AuthIndex: "second-index", Account: email})
	duplicateMatcher := newCredentialUsageMatcher(duplicate)
	for i := range duplicate {
		duplicate[i].SetUsageMatcher(duplicateMatcher)
	}
	ambiguous := windows()
	if err := a.credentialWindowUsage(ctx, duplicate[0], ambiguous, now); err != nil {
		t.Fatal(err)
	}
	current = ambiguous[0]["current_usage"].(*credentialWindowRange)
	previous = ambiguous[0]["previous_usage"].(*credentialWindowRange)
	if current.Matched || previous.Matched || current.Requests != 0 || previous.Requests != 0 || current.ScopeStatus != "incomplete" {
		t.Fatalf("shared email produced fabricated attribution/coverage: %+v %+v", current, previous)
	}
	var charged int
	a.db.QueryRow(`SELECT count(*) FROM api_key_quota_charges`).Scan(&charged)
	if charged != 0 {
		t.Fatal("window query changed billing")
	}
}

func TestCredentialWindowUsageDoesNotUseLifetimeFirstAsRetainedCoverage(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	today, _ := defaultTodayRange()
	now := today.Add(12 * time.Hour)
	email := "ggbo21feifei@gmail.com"
	credentialTotalsMessage(t, a, "forecast-old-archived", "current-index", email, "openai", today.AddDate(0, 0, -10), false)
	credentialTotalsMessage(t, a, "forecast-current-only", "current-index", email, "openai", now.Add(-time.Hour), false)
	if err := a.archiveUsage(context.Background(), today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	items := []credentialItem{{ID: "one", Name: "one.json", Provider: "codex", AuthIndex: "current-index", Account: email}}
	if _, err := a.loadCredentialUsage(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.First == nil || items[0].Stats.Requests != 2 {
		t.Fatal("lifetime fixture lacks old history")
	}
	windows := []map[string]any{{"name": "five_hour", "provider_window_id": "rate_limit / primary_window", "remaining_percent": 50.0, "period_seconds": int64(18000), "reset_at": now.Add(3 * time.Hour).Format(time.RFC3339)}}
	if err := a.credentialWindowUsage(context.Background(), items[0], windows, now); err != nil {
		t.Fatal(err)
	}
	current := windows[0]["current_usage"].(*credentialWindowRange)
	previous := windows[0]["previous_usage"].(*credentialWindowRange)
	if current.Matched || previous.Matched || current.Requests != 1 || previous.Requests != 0 || current.SyncStatus != "incomplete" || previous.SyncStatus != "incomplete" {
		t.Fatalf("lifetime first fabricated window completeness: %+v %+v", current, previous)
	}
}

func TestCredentialWindowUsageReuploadedFileDoesNotOverrideRetainedHistory(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	email := "ggbo21feifei@gmail.com"
	now := snapshotTestTime("2026-11-18T02:34:00+08:00")
	start := snapshotTestTime("2026-11-12T02:34:00+08:00")
	credentialTotalsMessage(t, a, "reupload-coverage", "current-index", email, "openai", snapshotTestTime("2026-11-01T00:00:00+08:00"), false)
	credentialTotalsMessage(t, a, "reupload-previous", "current-index", email, "openai", snapshotTestTime("2026-11-08T10:00:00+08:00"), false)
	credentialTotalsMessage(t, a, "reupload-current", "current-index", email, "openai", snapshotTestTime("2026-11-14T10:00:00+08:00"), false)
	item := credentialItem{ID: "one", Name: "one.json", Provider: "codex", AuthIndex: "current-index", Account: email, Created: "2026-11-12T10:00:00+08:00"}
	windows := []map[string]any{{"name": "weekly", "provider_window_id": "rate_limit / secondary_window", "remaining_percent": 55.0, "period_seconds": int64((7 * 24 * time.Hour).Seconds()), "reset_at": start.Add(7 * 24 * time.Hour).Format(time.RFC3339)}}
	if err := a.credentialWindowUsage(context.Background(), item, windows, now); err != nil {
		t.Fatal(err)
	}
	current := windows[0]["current_usage"].(*credentialWindowRange)
	previous := windows[0]["previous_usage"].(*credentialWindowRange)
	if !current.Matched || !previous.Matched || current.SyncStatus != "ready" || previous.SyncStatus != "ready" || current.Requests != 1 || previous.Requests != 1 {
		t.Fatalf("file upload time hid proven account history: current=%+v previous=%+v", current, previous)
	}
}
