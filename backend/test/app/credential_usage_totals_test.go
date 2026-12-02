package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func credentialTotalsMessage(t *testing.T, a *App, id, index, source, provider string, at time.Time, failed bool) UsageRecord {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"request_id": id, "api_key": "sk-snapshot-one", "timestamp": at.Format(time.RFC3339Nano), "provider": provider, "model": "snapshot-model", "source": source, "auth_index": index, "failed": failed, "input_tokens": 100, "output_tokens": 10, "cached_tokens": 25, "total_tokens": 110, "long_payload": strings.Repeat("telemetry", 1000)})
	return saveSnapshotMessage(t, a, data)
}

func TestCredentialTotalsCurrentEmailQueriesAndRecentTwentyOnly(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	now := time.Now().Add(-time.Hour)
	for i := 0; i < 25; i++ {
		credentialTotalsMessage(t, a, fmt.Sprintf("email-%d", i), "", "ggbo21feifei@gmail.com", "openai", now.Add(time.Duration(i)*time.Second), i%2 == 0)
	}
	credentialTotalsMessage(t, a, "conflicting-index", "unrelated-index", "ggbo21feifei@gmail.com", "openai", now.Add(time.Hour), false)
	items := []credentialItem{{Name: "one.json", AuthIndex: "current-index", Provider: "codex", Account: "ggbo21feifei@gmail.com"}}
	coverage, err := a.loadCredentialUsage(context.Background(), items)
	if err != nil {
		t.Fatal(err)
	}
	stat := items[0].Stats
	if stat.Requests != 25 || stat.Failed != 13 || stat.InputTokens != 2500 || stat.OutputTokens != 250 || stat.CachedTokens != 625 || stat.Tokens != 2750 || len(stat.Recent) != 20 || stat.Recent[0] || !stat.Recent[1] {
		t.Fatalf("stats=%+v", stat)
	}
	if stat.First == nil || *stat.First != dbTime(now) || stat.Latest != dbTime(now.Add(24*time.Second)) || coverage.First != dbTime(now) || coverage.Incomplete {
		t.Fatalf("dates/coverage stat=%+v coverage=%+v", stat, coverage)
	}
}

func TestCredentialTotalsSurviveArchivePriceChangesAndRestart(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today, _ := defaultTodayRange()
	old := today.AddDate(0, 0, -10).Add(time.Hour)
	current := today.Add(time.Hour)
	credentialTotalsMessage(t, a, "lifetime-old", "", "ggbo21feifei@gmail.com", "openai", old, false)
	credentialTotalsMessage(t, a, "lifetime-current", "current-index", "ggbo21feifei@gmail.com", "codex", current, true)
	items := []credentialItem{{Name: "one.json", AuthIndex: "current-index", Provider: "codex", Account: "ggbo21feifei@gmail.com"}}
	before, err := a.loadCredentialUsage(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.Requests != 2 || before.Incomplete {
		t.Fatalf("before=%+v coverage=%+v", items, before)
	}
	if err := a.archiveUsage(ctx, today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(ctx, today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	after, err := a.loadCredentialUsage(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	stat := items[0].Stats
	if stat.Requests != 2 || stat.Failed != 1 || stat.InputTokens != 200 || stat.OutputTokens != 20 || stat.CachedTokens != 50 || stat.Tokens != 220 || math.Abs(stat.Cost-.00034) > 1e-10 || len(stat.Recent) != 1 || stat.Recent[0] || after.Incomplete {
		t.Fatalf("archiving changed totals: %+v %+v", stat, after)
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=4,output_usd_per_million=4`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.loadCredentialUsage(ctx, items); err != nil {
		t.Fatal(err)
	}
	if math.Abs(items[0].Stats.Cost-.00051) > 1e-10 {
		t.Fatalf("archived frozen + live current prices=%v", items[0].Stats.Cost)
	}
	dataDir := a.runtime().DataDir
	a.Close()
	reopened, err := NewWithOptions(ctx, NewOptions{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	coverage, err := reopened.loadCredentialUsage(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.Requests != 2 || items[0].Stats.First == nil || *items[0].Stats.First != dbTime(old) || coverage.Incomplete {
		t.Fatalf("restart lost history: %+v %+v", items, coverage)
	}
	if err := reopened.archiveUsage(ctx, today.AddDate(0, 0, 10)); err != nil {
		t.Fatal(err)
	}
	if usageCount(reopened) != 0 {
		t.Fatal("details were not removed")
	}
	if _, err := reopened.loadCredentialUsage(ctx, items); err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.Requests != 2 || len(items[0].Stats.Recent) != 0 || math.Abs(items[0].Stats.Cost-.00051) > 1e-10 {
		t.Fatalf("removed details lost or duplicated totals: %+v", items[0].Stats)
	}
}

func legacyCredentialTotalsDB(t *testing.T) *App {
	t.Helper()
	a := newSnapshotTestApp(t)
	if _, err := a.db.Exec(`
		INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,cost_usd,updated_at)
		VALUES('2026-10-01','snapshot-member','','openai','snapshot-model','',0,'',2,0.00044,'2026-10-02T02:00:00+08:00');
		INSERT INTO usage_archive_dedup(dedupe_key,credential_accounted,credential_legacy) VALUES('legacy-1',0,1),('legacy-2',0,1);
		UPDATE credential_usage_coverage SET legacy_requests=2 WHERE id=1;
	`); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCredentialLegacyBackfillClaimsOverlapOnceAndOnlyMarksCompleteWhenCovered(t *testing.T) {
	t.Parallel()
	a := legacyCredentialTotalsDB(t)
	ctx := context.Background()
	coverage, err := a.loadCredentialUsage(ctx, nil)
	if err != nil || !coverage.Incomplete {
		t.Fatalf("legacy snapshots were falsely complete: %+v %v", coverage, err)
	}
	provider, model, source := "openai", "snapshot-model", "ggbo21feifei@gmail.com"
	price := ModelPrice{Provider: provider, Model: model, InputUSDPerMillion: 2, OutputUSDPerMillion: 2}
	prices := map[[2]string]ModelPrice{{provider, model}: price}
	first := snapshotTestTime("2026-10-01T01:00:00+08:00")
	one := UsageRecord{DedupeKey: "legacy-1", Provider: &provider, Model: &model, Source: &source, Timestamp: first, InputTokens: 100, OutputTokens: 10, TotalTokens: 110}
	two := one
	two.DedupeKey = "legacy-2"
	two.Timestamp = first.Add(time.Hour)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := archiveCredentialUsage(ctx, tx, []UsageRecord{one}, prices); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	var accounted, requests int
	a.db.QueryRow(`SELECT count(*) FROM usage_archive_dedup WHERE credential_accounted=1`).Scan(&accounted)
	a.db.QueryRow(`SELECT COALESCE(sum(requests),0) FROM credential_usage_snapshots`).Scan(&requests)
	if accounted != 0 || requests != 0 {
		t.Fatalf("rollback changed claim/ledger: %d/%d", accounted, requests)
	}
	apply := func(records []UsageRecord) {
		t.Helper()
		tx, err := a.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := archiveCredentialUsage(ctx, tx, records, prices); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	apply([]UsageRecord{one})
	coverage, err = a.loadCredentialUsage(ctx, nil)
	if err != nil || !coverage.Incomplete {
		t.Fatalf("partial backfill claimed completeness: %+v %v", coverage, err)
	}
	apply([]UsageRecord{one, two})
	price.InputUSDPerMillion = 999
	prices[[2]string{provider, model}] = price
	apply([]UsageRecord{one, two})
	var cost float64
	var firstText, lastText string
	a.db.QueryRow(`SELECT sum(requests),sum(cost_usd),min(first_at),max(last_at) FROM credential_usage_snapshots`).Scan(&requests, &cost, &firstText, &lastText)
	coverage, err = a.loadCredentialUsage(ctx, nil)
	if err != nil || coverage.Incomplete || requests != 2 || math.Abs(cost-.00044) > 1e-10 || firstText != dbTime(first) || lastText != dbTime(two.Timestamp) {
		t.Fatalf("overlap/replay coverage=%+v requests=%d cost=%v dates=%s/%s err=%v", coverage, requests, cost, firstText, lastText, err)
	}
	var snapRequests int
	var snapCost float64
	if err := a.db.QueryRow(`SELECT requests, cost_usd FROM usage_snapshots`).Scan(&snapRequests, &snapCost); err != nil || snapRequests != 2 || math.Abs(snapCost-0.00044) > 1e-10 {
		t.Fatalf("legacy snapshot changed: %d/%v err=%v", snapRequests, snapCost, err)
	}
}

func TestCredentialArchiveRejectsMissingTombstoneAndRollsBackClaimsOnWriteFailure(t *testing.T) {
	t.Parallel()
	a := legacyCredentialTotalsDB(t)
	ctx := context.Background()
	provider, source := "openai", "ggbo21feifei@gmail.com"
	record := UsageRecord{DedupeKey: "not-archived", Provider: &provider, Source: &source, Timestamp: time.Now(), InputTokens: 100, TotalTokens: 100}
	tx, _ := a.db.BeginTx(ctx, nil)
	if err := archiveCredentialUsage(ctx, tx, []UsageRecord{record}, nil); err == nil {
		t.Fatal("unarchived details were counted a second time")
	}
	tx.Rollback()
	if _, err := a.db.Exec(`CREATE TRIGGER reject_credential_total BEFORE INSERT ON credential_usage_snapshots BEGIN SELECT RAISE(ABORT,'injected total failure');END`); err != nil {
		t.Fatal(err)
	}
	record.DedupeKey = "legacy-1"
	tx, _ = a.db.BeginTx(ctx, nil)
	if err := archiveCredentialUsage(ctx, tx, []UsageRecord{record}, nil); err == nil {
		t.Fatal("expected SQL failure")
	}
	tx.Rollback()
	var accounted int
	a.db.QueryRow(`SELECT credential_accounted FROM usage_archive_dedup WHERE dedupe_key='legacy-1'`).Scan(&accounted)
	if accounted != 0 {
		t.Fatal("failed ledger write committed its claim")
	}
}

func TestCredentialTotalsRollbackWithSnapshotTransaction(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	today, _ := defaultTodayRange()
	credentialTotalsMessage(t, a, "atomic-credential-total", "", "ggbo21feifei@gmail.com", "openai", today.AddDate(0, 0, -10), false)
	if _, err := a.db.Exec(`CREATE TRIGGER reject_late_snapshot BEFORE INSERT ON usage_snapshots BEGIN SELECT RAISE(ABORT,'injected late snapshot failure');END`); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(context.Background(), today); err == nil {
		t.Fatal("expected snapshot write failure")
	}
	for table, want := range map[string]int{"usage_records": 1, "usage_archive_dedup": 0, "usage_snapshots": 0, "credential_usage_snapshots": 0, "api_key_quota_charges": 0} {
		if got := snapshotCount(t, a, table); got != want {
			t.Fatalf("%s=%d want%d after archive rollback", table, got, want)
		}
	}
	if _, err := a.db.Exec(`DROP TRIGGER reject_late_snapshot`); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(context.Background(), today); err != nil {
		t.Fatal(err)
	}
	var requests, accounted int
	a.db.QueryRow(`SELECT sum(requests) FROM credential_usage_snapshots`).Scan(&requests)
	a.db.QueryRow(`SELECT credential_accounted FROM usage_archive_dedup`).Scan(&accounted)
	if requests != 1 || accounted != 1 || usageCount(a) != 0 {
		t.Fatalf("retry total=%d accounted=%d details=%d", requests, accounted, usageCount(a))
	}
}

func TestCredentialSnapshotsDailyBuildRefreshLateAndRecentMerge(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today, _ := defaultTodayRange()
	now := today.Add(3 * time.Hour)
	yesterday := today.AddDate(0, 0, -1).Add(time.Hour)
	yDay := yesterday.Format("2006-01-02")

	// Seed a legacy archived row (day='') to verify manual refresh preserves it.
	if _, err := a.db.Exec(`INSERT INTO credential_usage_snapshots(day,provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at,recent_json,updated_at) VALUES('','openai','','','','ggbo21feifei@gmail.com',10,1,1000,100,250,1100,0.005,0,?,?,'[]','')`, dbTime(today.AddDate(0, 0, -40)), dbTime(today.AddDate(0, 0, -39))); err != nil {
		t.Fatal(err)
	}
	// Yesterday: 22 requests for cred1, 3 requests for cred2 (cred2 has 0 requests today).
	for i := 0; i < 22; i++ {
		credentialTotalsMessage(t, a, fmt.Sprintf("y-c1-%d", i), "idx-1", "ggbo21feifei@gmail.com", "codex", yesterday.Add(time.Duration(i)*time.Second), i%3 == 0)
	}
	for i := 0; i < 3; i++ {
		credentialTotalsMessage(t, a, fmt.Sprintf("y-c2-%d", i), "idx-2", "second@example.com", "codex", yesterday.Add(time.Duration(i)*time.Second), i == 1)
	}
	// Today: 3 requests for cred1 only.
	for i := 0; i < 3; i++ {
		credentialTotalsMessage(t, a, fmt.Sprintf("t-c1-%d", i), "idx-1", "ggbo21feifei@gmail.com", "codex", today.Add(time.Duration(i+1)*time.Minute), i == 0)
	}

	itemsBefore := []credentialItem{
		{Name: "one.json", AuthIndex: "idx-1", Provider: "codex", Account: "ggbo21feifei@gmail.com"},
		{Name: "two.json", AuthIndex: "idx-2", Provider: "codex", Account: "second@example.com"},
	}
	if _, err := a.loadCredentialUsage(ctx, itemsBefore); err != nil {
		t.Fatal(err)
	}

	// Run scheduled daily snapshot (materializes yesterday into usage_snapshots + credential_usage_snapshots).
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(now), now); err != nil {
		t.Fatal(err)
	}
	var snapRows int
	if err := a.db.QueryRow(`SELECT count(*) FROM credential_usage_snapshots WHERE day=?`, yDay).Scan(&snapRows); err != nil || snapRows != 2 {
		t.Fatalf("expected 2 daily credential snapshot rows for %s, got %d (err=%v)", yDay, snapRows, err)
	}

	itemsAfter := []credentialItem{
		{Name: "one.json", AuthIndex: "idx-1", Provider: "codex", Account: "ggbo21feifei@gmail.com"},
		{Name: "two.json", AuthIndex: "idx-2", Provider: "codex", Account: "second@example.com"},
	}
	if _, err := a.loadCredentialUsage(ctx, itemsAfter); err != nil {
		t.Fatal(err)
	}
	for idx := range itemsBefore {
		b, af := itemsBefore[idx].Stats, itemsAfter[idx].Stats
		if b.Requests != af.Requests || b.Failed != af.Failed || b.Tokens != af.Tokens || math.Abs(b.Cost-af.Cost) > 1e-9 || len(b.Recent) != len(af.Recent) {
			t.Fatalf("cred %d stats changed after daily snapshot: before=%+v after=%+v", idx, b, af)
		}
		for j := range b.Recent {
			if b.Recent[j] != af.Recent[j] {
				t.Fatalf("cred %d recent[%d] mismatch after daily snapshot: before=%v after=%v", idx, j, b.Recent, af.Recent)
			}
		}
	}
	// Verify cred2 (0 requests today) still got its 3 recent entries from yesterday's snapshot.
	if len(itemsAfter[1].Stats.Recent) != 3 {
		t.Fatalf("cred2 recent=%v want 3", itemsAfter[1].Stats.Recent)
	}

	// Late arrival for yesterday must extend credential_usage_snapshots without double counting.
	late := credentialTotalsMessage(t, a, "y-c1-late", "idx-1", "ggbo21feifei@gmail.com", "codex", yesterday.Add(time.Hour), false)
	a.runtime().UsageMu.Lock()
	err := a.snapshotLateUsage(ctx, late, now)
	a.runtime().UsageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	itemsLate := []credentialItem{
		{Name: "one.json", AuthIndex: "idx-1", Provider: "codex", Account: "ggbo21feifei@gmail.com"},
	}
	if _, err := a.loadCredentialUsage(ctx, itemsLate); err != nil {
		t.Fatal(err)
	}
	if itemsLate[0].Stats.Requests != 10+22+3+1 {
		t.Fatalf("late arrival total requests=%d want 36", itemsLate[0].Stats.Requests)
	}

	// Manual refresh after price change reprices yesterday's credential snapshot while preserving day=''.
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=2000,output_usd_per_million=2000`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	var legacyCost, yCost float64
	if err := a.db.QueryRow(`SELECT cost_usd FROM credential_usage_snapshots WHERE day=''`).Scan(&legacyCost); err != nil || math.Abs(legacyCost-0.005) > 1e-9 {
		t.Fatalf("legacy day='' cost changed: %v err=%v", legacyCost, err)
	}
	if err := a.db.QueryRow(`SELECT cost_usd FROM credential_usage_snapshots WHERE day=? AND auth_index='idx-2'`, yDay).Scan(&yCost); err != nil || math.Abs(yCost-3*0.17) > 1e-6 {
		t.Fatalf("refreshed yesterday cred2 cost=%v want %v (err=%v)", yCost, 3*0.17, err)
	}
}
