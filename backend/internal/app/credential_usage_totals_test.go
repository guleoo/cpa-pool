package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	backendMigrations "cpa-helper/backend/migrations"
)

func credentialTotalsMessage(t *testing.T, a *App, id, index, source, provider string, at time.Time, failed bool) UsageRecord {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"request_id": id, "api_key": "sk-snapshot-one", "timestamp": at.Format(time.RFC3339Nano), "provider": provider, "model": "snapshot-model", "source": source, "auth_index": index, "failed": failed, "input_tokens": 100, "output_tokens": 10, "cached_tokens": 25, "total_tokens": 110, "long_payload": strings.Repeat("telemetry", 1000)})
	return saveSnapshotMessage(t, a, data)
}

func TestCredentialTotalsMatchExactIdentityAndNeverFallbackConflictingIndex(t *testing.T) {
	items := []credentialItem{
		{ID: "one", Name: "one.json", AuthIndex: "one-index", Provider: "codex", Account: "ggbo21feifei@gmail.com"},
		{ID: "two", Name: "two.json", AuthIndex: "two-index", Provider: "claude", Account: "ggbo21feifei@gmail.com"},
	}
	matcher := newCredentialUsageMatcher(items)
	cases := []struct {
		name     string
		identity archivedCredentialIdentity
		want     int
	}{
		{"authorized OpenAI/Codex exact email", archivedCredentialIdentity{provider: "openai", account: "cpa", auth: "cpa", source: "ggbo21feifei@gmail.com"}, 0},
		{"email case", archivedCredentialIdentity{provider: "codex", source: "GGBO21FEIFEI@gmail.com"}, 0},
		{"provider partitions same email", archivedCredentialIdentity{provider: "claude", source: "ggbo21feifei@gmail.com"}, 1},
		{"exact filename", archivedCredentialIdentity{provider: "codex", account: "one.json"}, 0},
		{"index is authoritative", archivedCredentialIdentity{provider: "codex", index: "one-index", source: "ggbo21feifei@gmail.com"}, 0},
		{"unknown index blocks email fallback", archivedCredentialIdentity{provider: "codex", index: "old-index", source: "ggbo21feifei@gmail.com"}, -1},
		{"wrong provider index", archivedCredentialIdentity{provider: "claude", index: "one-index"}, -1},
		{"provider alone is not identity", archivedCredentialIdentity{provider: "codex", source: "codex"}, -1},
		{"filename conflict rejects index reuse", archivedCredentialIdentity{provider: "codex", index: "one-index", account: "replaced.json"}, -1},
		{"email conflict rejects index reuse", archivedCredentialIdentity{provider: "codex", index: "one-index", source: "other@example.com"}, -1},
		{"partial filename is not exact", archivedCredentialIdentity{provider: "codex", account: "prefix-one.json"}, -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := matcher.match(tc.identity)
			if got != tc.want {
				t.Fatalf("match=%d want%d", got, tc.want)
			}
		})
	}
	ambiguous := newCredentialUsageMatcher(append(items, credentialItem{ID: "third", Name: "three.json", Provider: "codex", Account: "ggbo21feifei@gmail.com"}))
	if index, uncertain := ambiguous.match(archivedCredentialIdentity{provider: "codex", source: "ggbo21feifei@gmail.com"}); index != -1 || !uncertain {
		t.Fatalf("ambiguous email was assigned index=%d uncertain=%v", index, uncertain)
	}
}

func TestCredentialTotalsCurrentEmailQueriesAndRecentTwentyOnly(t *testing.T) {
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
	a.Close()
	reopened, err := NewWithOptions(ctx, NewOptions{})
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
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE usage_archive_dedup(dedupe_key TEXT PRIMARY KEY);CREATE TABLE usage_snapshots(aggregates_json TEXT);INSERT INTO usage_snapshots VALUES('[{"Requests":2,"Cost":0.00044}]');INSERT INTO usage_archive_dedup VALUES('legacy-1'),('legacy-2');`); err != nil {
		t.Fatal(err)
	}
	migration, err := backendMigrations.FS.ReadFile("202611180001_credential_usage_totals.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(string(migration), "-- +goose Down")[0]
	if _, err := db.Exec(up); err != nil {
		t.Fatal(err)
	}
	return &App{db: db}
}

func TestCredentialLegacyBackfillClaimsOverlapOnceAndOnlyMarksCompleteWhenCovered(t *testing.T) {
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
	a.db.QueryRow(`SELECT COALESCE(sum(requests),0) FROM credential_usage_totals`).Scan(&requests)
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
	a.db.QueryRow(`SELECT sum(requests),sum(cost_usd),min(first_at),max(last_at) FROM credential_usage_totals`).Scan(&requests, &cost, &firstText, &lastText)
	coverage, err = a.loadCredentialUsage(ctx, nil)
	if err != nil || coverage.Incomplete || requests != 2 || math.Abs(cost-.00044) > 1e-10 || firstText != dbTime(first) || lastText != dbTime(two.Timestamp) {
		t.Fatalf("overlap/replay coverage=%+v requests=%d cost=%v dates=%s/%s err=%v", coverage, requests, cost, firstText, lastText, err)
	}
	var snapshot string
	a.db.QueryRow(`SELECT aggregates_json FROM usage_snapshots`).Scan(&snapshot)
	if snapshot != `[{"Requests":2,"Cost":0.00044}]` {
		t.Fatal("legacy snapshot changed")
	}
}

func TestCredentialArchiveRejectsMissingTombstoneAndRollsBackClaimsOnWriteFailure(t *testing.T) {
	a := legacyCredentialTotalsDB(t)
	ctx := context.Background()
	provider, source := "openai", "ggbo21feifei@gmail.com"
	record := UsageRecord{DedupeKey: "not-archived", Provider: &provider, Source: &source, Timestamp: time.Now(), InputTokens: 100, TotalTokens: 100}
	tx, _ := a.db.BeginTx(ctx, nil)
	if err := archiveCredentialUsage(ctx, tx, []UsageRecord{record}, nil); err == nil {
		t.Fatal("unarchived details were counted a second time")
	}
	tx.Rollback()
	if _, err := a.db.Exec(`CREATE TRIGGER reject_credential_total BEFORE INSERT ON credential_usage_totals BEGIN SELECT RAISE(ABORT,'injected total failure');END`); err != nil {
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
	a := newSnapshotTestApp(t)
	today, _ := defaultTodayRange()
	credentialTotalsMessage(t, a, "atomic-credential-total", "", "ggbo21feifei@gmail.com", "openai", today.AddDate(0, 0, -10), false)
	if _, err := a.db.Exec(`CREATE TRIGGER reject_late_snapshot BEFORE INSERT ON usage_snapshots BEGIN SELECT RAISE(ABORT,'injected late snapshot failure');END`); err != nil {
		t.Fatal(err)
	}
	if err := a.archiveUsage(context.Background(), today); err == nil {
		t.Fatal("expected snapshot write failure")
	}
	for table, want := range map[string]int{"usage_records": 1, "usage_archive_dedup": 0, "usage_snapshots": 0, "credential_usage_totals": 0, "api_key_quota_charges": 0, "user_quota_charges": 0} {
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
	a.db.QueryRow(`SELECT sum(requests) FROM credential_usage_totals`).Scan(&requests)
	a.db.QueryRow(`SELECT credential_accounted FROM usage_archive_dedup`).Scan(&accounted)
	if requests != 1 || accounted != 1 || usageCount(a) != 0 {
		t.Fatalf("retry total=%d accounted=%d details=%d", requests, accounted, usageCount(a))
	}
}
