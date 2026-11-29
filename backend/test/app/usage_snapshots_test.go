package apptest

import (
	"cpa-pool/backend/internal/app/usage"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newSnapshotTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	now := dbTime(time.Now())
	_, err = a.db.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES ('snapshot-member',?,?)`, now, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sk-snapshot-one", "sk-snapshot-two"} {
		_, err = a.db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES (?,1,?,?,?,?)`, hashAPIKey(key), key, strings.TrimPrefix(key, "sk-"), now, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = a.db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,updated_at) VALUES ('openai','snapshot-model',2,2,?),('codex','snapshot-model',2,2,?)`, now, now)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func snapshotTestTime(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}
func snapshotMessage(id, key, provider, at string, failed bool) []byte {
	raw, _ := json.Marshal(map[string]any{"request_id": id, "api_key": key, "provider": provider, "model": "snapshot-model", "timestamp": at, "failed": failed, "input_tokens": 100, "output_tokens": 10, "total_tokens": 110, "ttft_ms": 50})
	return raw
}
func saveSnapshotMessage(t *testing.T, a *App, raw []byte) UsageRecord {
	t.Helper()
	r, created, err := a.saveUsageMessage(context.Background(), raw)
	if err != nil || !created {
		t.Fatalf("save created=%v err=%v", created, err)
	}
	return r
}
func snapshotCount(t *testing.T, a *App, table string) int {
	t.Helper()
	var n int
	if err := a.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUsageSnapshotsGroupBySixDimensionsAndRetainBoundary(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotTestTime("2026-11-17T02:00:00+08:00")
	old := snapshotMessage("one", "sk-snapshot-one", "openai", "2026-11-09T15:00:00+08:00", false)
	saveSnapshotMessage(t, a, old)
	saveSnapshotMessage(t, a, snapshotMessage("two", "sk-snapshot-one", "openai", "2026-11-09T16:00:00+08:00", true))
	saveSnapshotMessage(t, a, snapshotMessage("three", "sk-snapshot-two", "openai", "2026-11-09T16:00:00+08:00", false))
	saveSnapshotMessage(t, a, snapshotMessage("four", "sk-snapshot-one", "codex", "2026-11-09T23:59:59+08:00", false))
	saveSnapshotMessage(t, a, snapshotMessage("boundary", "sk-snapshot-one", "openai", "2026-11-10T00:00:00+08:00", false))
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if n := snapshotCount(t, a, "usage_records"); n != 1 {
		t.Fatalf("retained=%d want1", n)
	}
	var distinctGroups int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT day, usage_username, api_key_hash, provider, model, endpoint FROM usage_snapshots)`).Scan(&distinctGroups); err != nil || distinctGroups != 3 {
		t.Fatalf("groups=%d err=%v want 3", distinctGroups, err)
	}
	if n := snapshotCount(t, a, "usage_archive_dedup"); n != 4 {
		t.Fatalf("dedupe=%d want4", n)
	}
	records, err := a.statisticsUsageRecords(ctx, UsageFilters{}, "")
	if err != nil {
		t.Fatal(err)
	}
	summary := usageSummaryFromRecords(UsageFilters{}, records, map[[2]string]ModelPrice{})
	if summary["total_records"] != 5 || summary["failed_records"] != 1 || summary["total_tokens"] != 550 {
		t.Fatalf("summary=%v", summary)
	}
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT day, usage_username, api_key_hash, provider, model, endpoint FROM usage_snapshots)`).Scan(&distinctGroups); err != nil || distinctGroups != 3 {
		t.Fatal(distinctGroups, err)
	}
	_, created, err := a.saveUsageMessage(ctx, old)
	if err != nil || created {
		t.Fatalf("replay created=%v err=%v", created, err)
	}
	if n := snapshotCount(t, a, "usage_records"); n != 1 {
		t.Fatal(n)
	}
	// Late arrivals contribute only once, to the existing six-dimensional row.
	saveSnapshotMessage(t, a, snapshotMessage("late", "sk-snapshot-one", "openai", "2026-11-09T10:00:00+08:00", false))
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT day, usage_username, api_key_hash, provider, model, endpoint FROM usage_snapshots)`).Scan(&distinctGroups); err != nil || distinctGroups != 3 {
		t.Fatal(distinctGroups, err)
	}
	success := false
	filtered, err := a.snapshotUsageRecords(ctx, UsageFilters{Failed: &success})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range filtered {
		count += usageRecordCount(r)
	}
	if count != 4 {
		t.Fatalf("success=%d", count)
	}
	rows, err := a.db.Query(`SELECT api_key_description, charges_json FROM usage_snapshots`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var desc, charges string
		if err = rows.Scan(&desc, &charges); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(desc, "sk-snapshot") || strings.Contains(charges, "sk-snapshot") {
			t.Fatal("snapshot contains raw API key")
		}
	}
}

func TestUsageSnapshotsFreezeCostAndPreserveBilling(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	snapPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "snapshot-plan",
		Name:                 "Snapshot Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          10,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: 1, FixedBalanceUSD: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshotMessage("billing", "sk-snapshot-one", "openai", "2026-11-08T23:00:00+08:00", false)
	saveSnapshotMessage(t, a, raw)
	var before float64
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, snapPlan.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "plan_charges") != 1 {
		t.Fatal("plan charge missing")
	}
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	var after float64
	a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, snapPlan.ID).Scan(&after)
	if before != after {
		t.Fatalf("plan used changed %f -> %f", before, after)
	}
	if snapshotCount(t, a, "plan_charges") != 1 {
		t.Fatal("archived plan charge lost")
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=2000,output_usd_per_million=2000`); err != nil {
		t.Fatal(err)
	}
	records, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil {
		t.Fatal(err)
	}
	prices, err := a.priceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	amount, missing := recordCost(records[0], prices)
	if missing || math.Abs(amount-0.00022) > 1e-8 {
		t.Fatalf("cost=%f missing=%v", amount, missing)
	}
	_, created, err := a.saveUsageMessage(ctx, raw)
	if created || err != nil {
		t.Fatal(created, err)
	}
	a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, snapPlan.ID).Scan(&after)
	if after != before {
		t.Fatal("replay charged again")
	}
	rows, err := a.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign key violation")
	}
}

func TestUsageSnapshotBatchRollbackAndPendingBilling(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotTestTime("2026-11-17T02:00:00+08:00")
	saveSnapshotMessage(t, a, snapshotMessage("rollback", "sk-snapshot-one", "openai", "2026-11-09T12:00:00+08:00", false))
	if _, err := a.db.Exec(`CREATE TRIGGER fail_archive BEFORE DELETE ON usage_records BEGIN SELECT RAISE(ABORT,'injected archive failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, now); err == nil {
		t.Fatal("expected failure")
	}
	if snapshotCount(t, a, "usage_records") != 1 || snapshotCount(t, a, "usage_snapshots") != 0 || snapshotCount(t, a, "usage_archive_dedup") != 0 {
		t.Fatal("partial archive committed")
	}
	a.db.Exec(`DROP TRIGGER fail_archive`)
	// An uncharged request belonging to a plan-controlled user must survive.
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	if _, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "pending-billing-plan",
		Name:                 "Pending Billing Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          10,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: 1, FixedBalanceUSD: 10}},
	}); err != nil {
		t.Fatal(err)
	}
	a.db.Exec(`UPDATE usage_records SET quota_settled=0`)
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 1 {
		t.Fatal("pending billing request removed")
	}
}

func TestUsageSnapshotCalendarAndHistoricalFilters(t *testing.T) {
	now := snapshotTestTime("2026-11-17T02:00:00+08:00")
	if got := snapshotCutoff(now, 7).Format(time.RFC3339); got != "2026-11-10T00:00:00+08:00" {
		t.Fatal(got)
	}
	for _, at := range []string{"2026-11-17T01:59:59+08:00", "2026-11-17T02:00:00+08:00"} {
		got, err := snapshotDueDay(snapshotTestTime(at), "02:00")
		if err != nil {
			t.Fatal(err)
		}
		want := "2026-11-17"
		if strings.Contains(at, "01:59") {
			want = "2026-11-16"
		}
		if got != want {
			t.Fatal(got, want)
		}
	}
	a := newSnapshotTestApp(t)
	saveSnapshotMessage(t, a, snapshotMessage("filters", "sk-snapshot-one", "openai", "2026-11-09T13:00:00+08:00", false))
	if err := a.archiveUsage(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	start := snapshotTestTime("2026-11-09T12:00:00+08:00")
	end := snapshotTestTime("2026-11-09T15:00:00+08:00")
	f, err := a.normalizeSnapshotFilters(context.Background(), UsageFilters{Start: &start, End: &end})
	if err != nil {
		t.Fatal(err)
	}
	if f.Start.Hour() != 0 || f.End.Day() != 10 || f.End.Hour() != 0 {
		t.Fatal(f)
	}
	endpoint := "/v1/responses"
	records, err := a.snapshotUsageRecords(context.Background(), UsageFilters{Endpoint: &endpoint})
	if err != nil || len(records) != 0 {
		t.Fatal(records, err)
	}
}

func TestUsageSnapshotsPreserveRenamedKeyLabelsWithoutExtraGroups(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	saveSnapshotMessage(t, a, snapshotMessage("before-rename", "sk-snapshot-one", "openai", "2026-11-09T12:00:00+08:00", false))
	if _, err := a.db.Exec(`UPDATE user_api_keys SET description='renamed' WHERE api_key_hash=?`, hashAPIKey("sk-snapshot-one")); err != nil {
		t.Fatal(err)
	}
	saveSnapshotMessage(t, a, snapshotMessage("after-rename", "sk-snapshot-one", "openai", "2026-11-09T13:00:00+08:00", false))
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	var distinctGroups int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT DISTINCT day, usage_username, api_key_hash, provider, model, endpoint FROM usage_snapshots)`).Scan(&distinctGroups); err != nil || distinctGroups != 1 {
		t.Fatalf("renaming created %d snapshot groups (err=%v)", distinctGroups, err)
	}
	for _, label := range []string{"snapshot-one", "renamed"} {
		records, err := a.snapshotUsageRecords(ctx, UsageFilters{APIKeyDescription: &label})
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 1 || usageRecordCount(records[0]) != 1 || records[0].KeyHash != hashAPIKey("sk-snapshot-one") {
			t.Fatalf("label %s: %v", label, records)
		}
	}
}

func TestUsageSnapshotRunnerCatchesUpOncePerDayAndStops(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	r := usage.NewSnapshotRunner(a.usageSvc)
	saveSnapshotMessage(t, a, snapshotMessage("scheduled", "sk-snapshot-one", "openai", "2026-11-09T12:00:00+08:00", false))
	now := snapshotTestTime("2026-11-17T02:00:00+08:00")
	r.Tick(ctx, now)
	var day string
	if err := a.db.QueryRow(`SELECT last_run_day FROM usage_snapshot_state WHERE id=1`).Scan(&day); err != nil {
		t.Fatal(err)
	}
	if day != "2026-11-17" || snapshotCount(t, a, "usage_records") != 0 {
		t.Fatal("scheduled archive not completed", day)
	}
	saveSnapshotMessage(t, a, snapshotMessage("next-day", "sk-snapshot-one", "openai", "2026-11-09T14:00:00+08:00", false))
	r.Tick(ctx, now.Add(time.Hour))
	if snapshotCount(t, a, "usage_records") != 1 {
		t.Fatal("ran more than once per day")
	}
	r.Tick(ctx, now.AddDate(0, 0, 1))
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "usage_snapshots") != 1 {
		t.Fatal("next day catchup failed")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	r.Start(cancelled)
	done := make(chan struct{})
	go func() { r.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not stop")
	}
}

func TestUsageSnapshotMultipleBatches(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO usage_records(created_at,timestamp,usage_username,api_key_description,provider,model,input_tokens,output_tokens,total_tokens,dedupe_key,api_key_hash) VALUES(?,?,'snapshot-member','batch','openai','snapshot-model',1,1,2,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1002; i++ {
		if _, err := stmt.Exec(dbTime(time.Now()), "2026-11-09T12:00:00+08:00", fmt.Sprintf("batch-%d", i), hashAPIKey("sk-snapshot-one")); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "usage_snapshots") != 1 || snapshotCount(t, a, "usage_archive_dedup") != 1002 {
		t.Fatal("multi-batch archive mismatch")
	}
	records, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].RecordCount != 1002 || records[0].TotalTokens != 2004 {
		t.Fatalf("bad multi-batch totals: %v", records)
	}
}

func TestUsageSnapshotsOverviewHTTPAndAccountIsolation(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	saveSnapshotMessage(t, a, snapshotMessage("http-success", "sk-snapshot-one", "openai", "2026-11-09T12:00:00+08:00", false))
	saveSnapshotMessage(t, a, snapshotMessage("http-failed", "sk-snapshot-one", "openai", "2026-11-09T14:00:00+08:00", true))
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	cfg, err := a.loadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookieResponse := httptest.NewRecorder()
	if err := setSessionCookie(cookieResponse, 1, cfg.SessionSecret); err != nil {
		t.Fatal(err)
	}
	call := func(path string) map[string]any {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		for _, cookie := range cookieResponse.Result().Cookies() {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		a.Routes().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("HTTP %s: %d %s", path, response.Code, response.Body.String())
		}
		var data map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	// The response must expose the actual complete-day range, never the old half-day input.
	data := call("/api/usage/overview?start=2026-11-09T12:00:00&end=2026-11-09T15:00:00")
	summary := data["summary"].(map[string]any)
	if summary["total_records"] != float64(2) || summary["failed_records"] != float64(1) || summary["contains_snapshots"] != true || summary["start"] != "2026-11-09T00:00:00+08:00" || summary["end"] != "2026-11-10T00:00:00+08:00" {
		t.Fatal(summary)
	}
	data = call("/api/usage/overview?start=2026-11-09T00:00:00&end=2026-11-10T00:00:00&failed=true")
	if data["summary"].(map[string]any)["total_records"] != float64(1) {
		t.Fatal(data)
	}
	detail := call("/api/usage/records?start=2026-11-09T00:00:00&end=2026-11-10T00:00:00")
	if len(detail["items"].([]any)) != 0 {
		t.Fatal("snapshots masquerade as details")
	}
	// A different user's signed session must not see the member's historical snapshots.
	stamp := dbTime(time.Now())
	result, err := a.db.Exec(`INSERT INTO users(username,created_at,updated_at)VALUES('other',?,?)`, stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := result.LastInsertId()
	cookieResponse = httptest.NewRecorder()
	if err := setSessionCookie(cookieResponse, int(uid), cfg.SessionSecret); err != nil {
		t.Fatal(err)
	}
	data = call("/api/usage/overview?scope=admin&start=2026-11-09T00:00:00&end=2026-11-10T00:00:00")
	if data["summary"].(map[string]any)["total_records"] != float64(0) {
		t.Fatal("cross-user snapshot access")
	}
}
