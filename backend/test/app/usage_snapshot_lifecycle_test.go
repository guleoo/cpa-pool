package apptest

import (
	"cpa-pool/backend/internal/app/usage"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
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
	rows, err := a.db.Query(`
		SELECT failed, api_key_description, requests, input_tokens, output_tokens, cached_tokens,
		       cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens,
		       cost_usd, unpriced_count, ttft_sum, ttft_count,
		       first_at, last_at, charges_json
		FROM usage_snapshots WHERE day=?
	`, day)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []snapshotBucket
	for rows.Next() {
		var b snapshotBucket
		var firstAt, lastAt, chargesJSON string
		if err := rows.Scan(
			&b.Failed, &b.Description, &b.Requests, &b.Input, &b.Output, &b.Cached,
			&b.CacheRead, &b.CacheCreation, &b.Reasoning, &b.Total,
			&b.Cost, &b.Unpriced, &b.TTFTSum, &b.TTFTCount,
			&firstAt, &lastAt, &chargesJSON,
		); err != nil {
			t.Fatal(err)
		}
		if firstAt != "" {
			b.First, _ = parseDBTime(firstAt)
		}
		if lastAt != "" {
			b.Last, _ = parseDBTime(lastAt)
		}
		if chargesJSON != "" && chargesJSON != "{}" {
			if err := json.Unmarshal([]byte(chargesJSON), &b.Charges); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, b)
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
	createdAt := dbTime(time.Now())
	recordedAt := dbTime(day.Add(time.Hour))
	dayPrefix := "seed-" + day.Format("20060102") + "-"
	keyHash := hashAPIKey("sk-snapshot-one")
	const batchSize = 500
	const insertPrefix = `INSERT INTO usage_records(created_at,timestamp,usage_username,api_key_description,provider,model,input_tokens,output_tokens,total_tokens,dedupe_key,api_key_hash) VALUES `
	const rowTuple = `(?,?,'snapshot-member','snapshot-one','openai','snapshot-model',100,10,110,?,?)`
	for start := 0; start < n; start += batchSize {
		end := min(start+batchSize, n)
		count := end - start
		var b strings.Builder
		b.Grow(len(insertPrefix) + count*(len(rowTuple)+1))
		b.WriteString(insertPrefix)
		args := make([]any, 0, count*4)
		for i := start; i < end; i++ {
			if i > start {
				b.WriteByte(',')
			}
			b.WriteString(rowTuple)
			args = append(args, createdAt, recordedAt, fmt.Sprintf("%s%d", dayPrefix, i), keyHash)
		}
		if _, err := tx.Exec(b.String(), args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotLifecycleDailyRetainsDetailsAndLateArrivalIsIdempotent(t *testing.T) {
	t.Parallel()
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
	if snapshotCount(t, a, "usage_records") != 2 || lifecycleCovered(t, a) != 1 || snapshotCount(t, a, "usage_archive_dedup") != 0 || snapshotCount(t, a, "credential_usage_snapshots") != 1 {
		t.Fatal("materialization deleted details, archived tombstones, or missed credential snapshot")
	}
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	late := saveSnapshotMessage(t, a, snapshotMessage("daily-late", "sk-snapshot-one", "openai", old.Add(time.Minute).Format(time.RFC3339), false))
	a.runtime().UsageMu.Lock()
	err := a.snapshotLateUsage(ctx, late, now)
	a.runtime().UsageMu.Unlock()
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
	t.Parallel()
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
	chargesRaw, _ := json.Marshal(map[string]snapshotCharge{"audit": {Records: 7, Amount: 5}})
	lifecycleExec(t, a, `INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,cost_usd,charges_json,updated_at) VALUES(?,'snapshot-member',?,'openai','snapshot-model','',0,'snapshot-one',7,5,?,?)`, opaqueDay, hashAPIKey("sk-snapshot-one"), string(chargesRaw), dbTime(now))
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
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -10)
	day := old.Format("2006-01-02")
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	lifePlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "lifecycle-plan",
		Name:                 "Lifecycle Plan",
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
	raw := snapshotMessage("purge-billed", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false)
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	payload["source"] = "account@example.com"
	raw, _ = json.Marshal(payload)
	saveSnapshotMessage(t, a, raw)
	var usedBefore float64
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, lifePlan.ID).Scan(&usedBefore); err != nil {
		t.Fatal(err)
	}
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "plan_charges") != 1 {
		t.Fatal("daily generation removed plan charge ledger")
	}
	lifecycleExec(t, a, `UPDATE model_prices SET input_usd_per_million=2000,output_usd_per_million=2000`)
	lifecycleExec(t, a, `CREATE TRIGGER fail_covered_purge BEFORE DELETE ON usage_records BEGIN SELECT RAISE(ABORT,'fail covered purge'); END`)
	if err := a.archiveUsage(ctx, now); err == nil {
		t.Fatal("expected purge rollback")
	}
	if snapshotCount(t, a, "usage_archive_dedup") != 0 || snapshotCount(t, a, "credential_usage_snapshots") != 1 || snapshotCount(t, a, "plan_charges") != 1 {
		t.Fatal("purge partially committed")
	}
	lifecycleExec(t, a, `DROP TRIGGER fail_covered_purge`)
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "usage_archive_dedup") != 1 || snapshotCount(t, a, "plan_charges") != 1 {
		t.Fatal("purge missing durable transition")
	}
	if n, cost := lifecycleTotals(t, a, day); n != 1 || math.Abs(cost-.00022) > 1e-9 {
		t.Fatal("covered purge changed snapshot statistics", n, cost)
	}
	var credentialRequests int
	var credentialCost float64
	var recentJSON string
	if err := a.db.QueryRow(`SELECT requests,cost_usd,recent_json FROM credential_usage_snapshots WHERE day=? AND source='account@example.com'`, day).Scan(&credentialRequests, &credentialCost, &recentJSON); err != nil || credentialRequests != 1 || math.Abs(credentialCost-.00022) > 1e-9 || recentJSON != "[]" {
		t.Fatal("credential covered purge snapshot", credentialRequests, credentialCost, recentJSON, err)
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
	var usedAfter float64
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, lifePlan.ID).Scan(&usedAfter); err != nil || usedAfter != usedBefore {
		t.Fatal("lifecycle charged twice", usedBefore, usedAfter, err)
	}
}

func TestSnapshotLifecyclePendingBillingSurvivesCoveredPurge(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(2 * time.Hour)
	old := now.AddDate(0, 0, -10)
	saveSnapshotMessage(t, a, snapshotMessage("pending-covered", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false))
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	pendPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "pending-plan",
		Name:                 "Pending Plan",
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
	lifecycleExec(t, a, `UPDATE usage_records SET quota_settled=0`)
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 1 || lifecycleCovered(t, a) != 1 {
		t.Fatal("pending plan bill removed")
	}
	lifecycleExec(t, a, `DELETE FROM plans WHERE id=?`, pendPlan.ID)
	lifecycleExec(t, a, `INSERT INTO api_key_quotas(id,limit_usd,used_usd,started_at) VALUES('pending',5,0,'2000-01-01T00:00:00+08:00')`)
	lifecycleExec(t, a, `INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'pending')`, hashAPIKey("sk-snapshot-one"))
	lifecycleExec(t, a, `UPDATE usage_records SET quota_settled=0`)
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
	t.Parallel()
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

func TestSnapshotLifecycleRefreshLargeDay(t *testing.T) {
	t.Parallel()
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
}

func TestSnapshotLifecycleStartupBeforeScheduleAndNonBlockingStop(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := snapshotMidnight(time.Now()).Add(time.Hour)
	old := now.AddDate(0, 0, -1)
	lifecycleSeed(t, a, old, 5)
	// Catch-up before the configured 02:00 schedule still uses today's midnight.
	r := usage.NewSnapshotRunner(a.usageSvc)
	r.Tick(ctx, now)
	if lifecycleCovered(t, a) != 5 {
		t.Fatal("startup catch-up stopped at previous scheduled midnight")
	}
	// Starting never waits for the background snapshot mutex and Stop cancels it.
	lifecycleExec(t, a, `UPDATE usage_snapshot_state SET last_run_day='' WHERE id=1`)
	a.runtime().SnapshotMu.Lock()
	r2 := usage.NewSnapshotRunner(a.usageSvc)
	started := make(chan struct{})
	go func() { r2.Start(ctx); close(started) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		a.runtime().SnapshotMu.Unlock()
		t.Fatal("snapshot startup blocked")
	}
	stopped := make(chan struct{})
	go func() { r2.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		a.runtime().SnapshotMu.Unlock()
		t.Fatal("snapshot cancellation blocked")
	}
	a.runtime().SnapshotMu.Unlock()
}
