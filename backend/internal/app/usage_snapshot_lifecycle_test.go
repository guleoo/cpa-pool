package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	backendMigrations "cpa-helper/backend/migrations"
	"github.com/pressly/goose/v3"
)

func lifecycleExec(t *testing.T, a *App, query string, args ...any) {
	t.Helper()
	if _, err := a.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func lifecycleCovered(t *testing.T, a *App) int {
	t.Helper()
	var n int
	if err := a.db.QueryRow(`SELECT count(*) FROM usage_records WHERE snapshot_covered=1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func lifecycleBuckets(t *testing.T, a *App, day string) []snapshotBucket {
	t.Helper()
	rows, err := a.db.Query(`SELECT aggregates_json FROM usage_snapshots WHERE day=?`, day)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []snapshotBucket
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var b []snapshotBucket
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b...)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
func lifecycleTotals(t *testing.T, a *App, day string) (int, float64) {
	t.Helper()
	var n int
	var cost float64
	for _, b := range lifecycleBuckets(t, a, day) {
		n += b.Requests
		cost += b.Cost
	}
	return n, cost
}
func lifecycleSeed(t *testing.T, a *App, day time.Time, n int) {
	t.Helper()
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO usage_records(created_at,timestamp,usage_username,api_key_description,provider,model,input_tokens,output_tokens,total_tokens,dedupe_key,raw_json,api_key_hash) VALUES(?,?,'snapshot-member','snapshot-one','openai','snapshot-model',100,10,110,?,'{}',?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		if _, err := stmt.Exec(dbTime(time.Now()), dbTime(day.Add(time.Hour)), fmt.Sprintf("seed-%s-%d", day.Format("20060102"), i), hashAPIKey("sk-snapshot-one")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotLifecycleDailyRetainsDetailsAndLateArrivalIsIdempotent(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -1)
	day := old.Format("2006-01-02")
	raw := snapshotMessage("daily-old", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false)
	saveSnapshotMessage(t, a, raw)
	saveSnapshotMessage(t, a, snapshotMessage("today", "sk-snapshot-one", "openai", now.Format(time.RFC3339), true))
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 2 || lifecycleCovered(t, a) != 1 || snapshotCount(t, a, "usage_archive_dedup") != 0 || snapshotCount(t, a, "credential_usage_totals") != 0 {
		t.Fatal("materialization deleted details or archived billing/credential identity")
	}
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	late := saveSnapshotMessage(t, a, snapshotMessage("daily-late", "sk-snapshot-one", "openai", old.Add(time.Minute).Format(time.RFC3339), false))
	a.usageMu.Lock()
	err := a.snapshotLateUsage(ctx, late, now)
	a.usageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := a.saveUsageMessage(ctx, raw); err != nil || created {
		t.Fatal("retained covered replay not idempotent", created, err)
	}
	if n, cost := lifecycleTotals(t, a, day); n != 2 || math.Abs(cost-.00044) > 1e-9 {
		t.Fatalf("late totals=%d/%g", n, cost)
	}
	if lifecycleCovered(t, a) != 2 {
		t.Fatal("late arrival not covered")
	}
	saveSnapshotMessage(t, a, snapshotMessage("new-historical-day", "sk-snapshot-one", "openai", old.AddDate(0, 0, -1).Format(time.RFC3339), false))
	if lifecycleCovered(t, a) != 2 {
		t.Fatal("new historical day should await daily materialization")
	}
	records, err := a.statisticsUsageRecords(ctx, UsageFilters{}, "")
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, r := range records {
		total += usageRecordCount(r)
	}
	if total != 4 {
		t.Fatalf("snapshot+retained double count: %d", total)
	}
}

func TestSnapshotLifecycleRefreshRepricesCompleteAndAppendsOpaqueDay(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	complete := now.AddDate(0, 0, -1)
	opaque := now.AddDate(0, 0, -2)
	opaqueDay := opaque.Format("2006-01-02")
	saveSnapshotMessage(t, a, snapshotMessage("complete", "sk-snapshot-one", "openai", complete.Format(time.RFC3339), false))
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	historical := []snapshotBucket{{Description: "snapshot-one", Requests: 7, Cost: 5, Charges: map[string]snapshotCharge{"audit": {Records: 7, Amount: 5}}}}
	raw, _ := json.Marshal(historical)
	lifecycleExec(t, a, `INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,aggregates_json,updated_at) VALUES(?,'snapshot-member',?,'openai','snapshot-model','',?,?)`, opaqueDay, hashAPIKey("sk-snapshot-one"), string(raw), dbTime(now))
	lifecycleExec(t, a, `INSERT INTO usage_snapshot_days(day,details_complete,updated_at) VALUES(?,0,?)`, opaqueDay, dbTime(now))
	lifecycleSeed(t, a, opaque, 1)
	saveSnapshotMessage(t, a, snapshotMessage("refresh-today", "sk-snapshot-one", "openai", now.Format(time.RFC3339), false))
	lifecycleExec(t, a, `UPDATE model_prices SET input_usd_per_million=2000,output_usd_per_million=2000`)
	result, err := a.refreshUsageSnapshots(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.RebuiltDays != 1 || result.PreservedDays != 1 || result.Records != 2 {
		t.Fatalf("refresh=%+v", result)
	}
	if n, cost := lifecycleTotals(t, a, complete.Format("2006-01-02")); n != 1 || math.Abs(cost-.22) > 1e-9 {
		t.Fatalf("reprice=%d/%g", n, cost)
	}
	if n, cost := lifecycleTotals(t, a, opaqueDay); n != 8 || math.Abs(cost-5.22) > 1e-9 {
		t.Fatalf("opaque=%d/%g", n, cost)
	}
	if b := lifecycleBuckets(t, a, opaqueDay); len(b) != 1 || b[0].Charges["audit"].Amount != 5 {
		t.Fatal("opaque billing audit changed", b)
	}
	if snapshotCount(t, a, "usage_records") != 3 || lifecycleCovered(t, a) != 2 {
		t.Fatal("refresh changed detail retention or covered today")
	}
	lifecycleExec(t, a, `UPDATE model_prices SET input_usd_per_million=4000,output_usd_per_million=4000`)
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	if n, cost := lifecycleTotals(t, a, opaqueDay); n != 8 || math.Abs(cost-5.22) > 1e-9 {
		t.Fatal("opaque day was repriced/duplicated", n, cost)
	}
}

func TestSnapshotLifecycleCoveredPurgePreservesFrozenCostAndBilling(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -10)
	day := old.Format("2006-01-02")
	lifecycleExec(t, a, `UPDATE users SET quota_lifetime_usd=10 WHERE id=1`)
	raw := snapshotMessage("purge-billed", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false)
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	payload["source"] = "account@example.com"
	raw, _ = json.Marshal(payload)
	saveSnapshotMessage(t, a, raw)
	var balance float64
	if err := a.db.QueryRow(`SELECT quota_lifetime_usd FROM users WHERE id=1`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "user_quota_charges") != 1 {
		t.Fatal("daily generation removed charge ledger")
	}
	lifecycleExec(t, a, `UPDATE model_prices SET input_usd_per_million=2000,output_usd_per_million=2000`)
	lifecycleExec(t, a, `CREATE TRIGGER fail_covered_purge BEFORE DELETE ON usage_records BEGIN SELECT RAISE(ABORT,'fail covered purge'); END`)
	if err := a.archiveUsage(ctx, now); err == nil {
		t.Fatal("expected purge rollback")
	}
	if snapshotCount(t, a, "usage_archive_dedup") != 0 || snapshotCount(t, a, "credential_usage_totals") != 0 || snapshotCount(t, a, "user_quota_charges") != 1 {
		t.Fatal("purge partially committed")
	}
	lifecycleExec(t, a, `DROP TRIGGER fail_covered_purge`)
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "usage_archive_dedup") != 1 || snapshotCount(t, a, "user_quota_charges") != 0 {
		t.Fatal("purge missing durable transition")
	}
	if n, cost := lifecycleTotals(t, a, day); n != 1 || math.Abs(cost-.00022) > 1e-9 {
		t.Fatal("covered purge changed snapshot statistics", n, cost)
	}
	var credentialRequests int
	var credentialCost float64
	if err := a.db.QueryRow(`SELECT requests,cost_usd FROM credential_usage_totals WHERE source='account@example.com'`).Scan(&credentialRequests, &credentialCost); err != nil || credentialRequests != 1 || math.Abs(credentialCost-.22) > 1e-9 {
		t.Fatal("credential deletion totals", credentialRequests, credentialCost, err)
	}
	b := lifecycleBuckets(t, a, day)
	if len(b) != 1 || len(b[0].Charges) != 1 {
		t.Fatal("missing audit", b)
	}
	var complete bool
	if err := a.db.QueryRow(`SELECT details_complete FROM usage_snapshot_days WHERE day=?`, day).Scan(&complete); err != nil || complete {
		t.Fatal("deleted day still rebuildable", complete, err)
	}
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, created, err := a.saveUsageMessage(ctx, raw); err != nil || created {
		t.Fatal("deleted replay", created, err)
	}
	var after float64
	if err := a.db.QueryRow(`SELECT quota_lifetime_usd FROM users WHERE id=1`).Scan(&after); err != nil || after != balance {
		t.Fatal("lifecycle charged twice", balance, after, err)
	}
}

func TestSnapshotLifecyclePendingBillingSurvivesCoveredPurge(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -10)
	saveSnapshotMessage(t, a, snapshotMessage("pending-covered", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false))
	lifecycleExec(t, a, `UPDATE users SET quota_lifetime_usd=10 WHERE id=1`)
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 1 || lifecycleCovered(t, a) != 1 {
		t.Fatal("pending user bill removed")
	}
	lifecycleExec(t, a, `UPDATE users SET quota_lifetime_usd=NULL WHERE id=1`)
	lifecycleExec(t, a, `INSERT INTO api_key_quotas(id,limit_usd,used_usd,started_at) VALUES('pending',5,0,'2000-01-01T00:00:00+08:00')`)
	lifecycleExec(t, a, `INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'pending')`, hashAPIKey("sk-snapshot-one"))
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 1 {
		t.Fatal("pending key bill removed")
	}
	if err := a.recoverQuotaCharges(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "api_key_quota_charges") != 1 {
		t.Fatal("recovered key bill not retained")
	}
}

func TestSnapshotLifecycleBatchesAreAtomicAndRetryDoesNotDoubleCount(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -1)
	day := old.Format("2006-01-02")
	lifecycleSeed(t, a, old, 1002)
	lifecycleExec(t, a, `CREATE TRIGGER fail_second_batch BEFORE UPDATE OF snapshot_covered ON usage_records WHEN NEW.id=1001 BEGIN SELECT RAISE(ABORT,'fail second batch'); END`)
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err == nil {
		t.Fatal("expected second batch failure")
	}
	if n, _ := lifecycleTotals(t, a, day); n != 1000 || lifecycleCovered(t, a) != 1000 {
		t.Fatal("incorrect partial batch commit", n)
	}
	records, err := a.statisticsUsageRecords(ctx, UsageFilters{}, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range records {
		n += usageRecordCount(r)
	}
	if n != 1002 {
		t.Fatal("partial generation changed logical total", n)
	}
	lifecycleExec(t, a, `DROP TRIGGER fail_second_batch`)
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if n, _ := lifecycleTotals(t, a, day); n != 1002 || lifecycleCovered(t, a) != 1002 {
		t.Fatal("retry double counted", n)
	}
	lifecycleExec(t, a, `UPDATE model_prices SET input_usd_per_million=4000`)
	lifecycleExec(t, a, `CREATE TRIGGER fail_refresh BEFORE UPDATE OF snapshot_covered ON usage_records WHEN NEW.id=1001 BEGIN SELECT RAISE(ABORT,'fail refresh'); END`)
	before, cost := lifecycleTotals(t, a, day)
	if _, err := a.refreshUsageSnapshots(ctx, now); err == nil {
		t.Fatal("expected atomic force rebuild failure")
	}
	if after, costAfter := lifecycleTotals(t, a, day); after != before || costAfter != cost {
		t.Fatal("force rebuild partially replaced day", before, after, cost, costAfter)
	}
}

func TestSnapshotLifecycleRefreshLargeDayAndStartupBeforeSchedule(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(time.Hour)
	old := now.AddDate(0, 0, -1)
	lifecycleSeed(t, a, old, 33000)
	// Force refresh must exceed SQLite's usual 32766 bound-parameter limit safely.
	result, err := a.refreshUsageSnapshots(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.Records != 33000 || lifecycleCovered(t, a) != 33000 {
		t.Fatal("large day not covered", result)
	}
	// Catch-up before the configured 02:00 schedule still uses today's midnight.
	lifecycleExec(t, a, `DELETE FROM usage_snapshots`)
	lifecycleExec(t, a, `DELETE FROM usage_snapshot_days`)
	lifecycleExec(t, a, `UPDATE usage_records SET snapshot_covered=0`)
	r := &UsageSnapshotRunner{app: a}
	r.tick(ctx, now)
	if lifecycleCovered(t, a) != 33000 {
		t.Fatal("startup catch-up stopped at previous scheduled midnight")
	}
	// Starting never waits for the background snapshot mutex and Stop cancels it.
	lifecycleExec(t, a, `UPDATE usage_snapshot_state SET last_run_day='' WHERE id=1`)
	a.snapshotMu.Lock()
	r2 := &UsageSnapshotRunner{app: a}
	started := make(chan struct{})
	go func() { r2.Start(ctx); close(started) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		a.snapshotMu.Unlock()
		t.Fatal("snapshot startup blocked")
	}
	stopped := make(chan struct{})
	go func() { r2.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		a.snapshotMu.Unlock()
		t.Fatal("snapshot cancellation blocked")
	}
	a.snapshotMu.Unlock()
}

func TestSnapshotLifecycleMigrationPreservesOpaqueHistory(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "upgrade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(backendMigrations.FS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpToContext(ctx, db, ".", 202611180001); err != nil {
		t.Fatal(err)
	}
	raw := `[{"Requests":7,"Cost":5,"Charges":{"audit":{"Records":7}}}]`
	if _, err := db.Exec(`INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,aggregates_json,updated_at) VALUES('2026-11-01','member','hash','openai','model','',?,'2026-11-17T02:00:00+08:00')`, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_records(created_at,timestamp,dedupe_key,raw_json) VALUES('2026-11-17T00:00:00+08:00','2026-11-02T00:00:00+08:00','retained','{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_archive_dedup(dedupe_key,credential_accounted,credential_legacy) VALUES('deleted',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE usage_snapshot_state SET last_run_day='2026-11-17' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		t.Fatal(err)
	}
	var complete, covered bool
	var stored, last string
	var accounted, legacy int
	if err := db.QueryRow(`SELECT details_complete FROM usage_snapshot_days WHERE day='2026-11-01'`).Scan(&complete); err != nil || complete {
		t.Fatal("legacy day allowed rebuild", complete, err)
	}
	if err := db.QueryRow(`SELECT aggregates_json FROM usage_snapshots`).Scan(&stored); err != nil || stored != raw {
		t.Fatal("legacy snapshot altered", stored, err)
	}
	if err := db.QueryRow(`SELECT snapshot_covered FROM usage_records`).Scan(&covered); err != nil || covered {
		t.Fatal("retained record incorrectly covered", covered, err)
	}
	if err := db.QueryRow(`SELECT credential_accounted,credential_legacy FROM usage_archive_dedup WHERE dedupe_key='deleted'`).Scan(&accounted, &legacy); err != nil || accounted != 1 || legacy != 1 {
		t.Fatal("dedupe identity flags changed", err)
	}
	if err := db.QueryRow(`SELECT last_run_day FROM usage_snapshot_state WHERE id=1`).Scan(&last); err != nil || last != "" {
		t.Fatal("new lifecycle catch-up suppressed", last, err)
	}
}
