package apptest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cpa-pool/backend/internal/app/core"
	backendMigrations "cpa-pool/backend/migrations"

	"github.com/pressly/goose/v3"
)

func TestRunMigrationsCreatesGooseVersionAndFinalSchema(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())

	app, err := New()
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	defer app.Close()

	requiredTables := []string{
		"app_settings",
		"users",
		"user_api_keys",
		"collector_state",
		"account_inspection_state",
		"credential_auto_reset_state",
		"pool_resources",
		"pool_resource_windows",
		"plans",
		"plan_members",
		"plan_charges",
		"plan_logs",
		"router_sync_settings",
		"model_prices",
		"usage_records",
		"usage_record_payloads",
		"usage_snapshots",
		"usage_snapshot_state",
		"usage_snapshot_days",
		"usage_archive_dedup",
		"api_key_quotas",
		"api_key_quota_hashes",
		"api_key_quota_charges",
		"credential_usage_snapshots",
		"credential_usage_coverage",
	}
	for _, table := range requiredTables {
		if !testTableExists(t, app.db, table) {
			t.Fatalf("baseline table %s was not created", table)
		}
	}
	for _, legacyTable := range []string{"codex_window_forecasts", "user_quota_charges", "user_card_shop_favorites", "credential_usage_totals"} {
		if testTableExists(t, app.db, legacyTable) {
			t.Fatalf("removed legacy table %s should not exist in clean cpa-pool schema", legacyTable)
		}
	}

	requiredColumns := []struct {
		table  string
		column string
	}{
		{"usage_records", "usage_username"},
		{"usage_records", "api_key_hash"},
		{"usage_records", "cache_read_tokens"},
		{"usage_records", "cache_creation_tokens"},
		{"usage_records", "reasoning_effort"},
		{"usage_records", "ttft_ms"},
		{"usage_records", "snapshot_covered"},
		{"usage_records", "quota_settled"},
		{"usage_records", "service_tier"},
		{"usage_records", "auth_type"},
		{"usage_records", "requested_model"},
		{"usage_records", "resolved_model"},
		{"usage_records", "response_model"},
		{"usage_records", "fail_status_code"},
		{"usage_records", "fail_summary"},
		{"usage_records", "plan_id"},
		{"usage_record_payloads", "raw_json"},
		{"usage_snapshots", "plan_id"},
		{"usage_snapshots", "requests"},
		{"usage_snapshots", "cost_usd"},
		{"usage_snapshots", "charges_json"},
		{"credential_usage_snapshots", "day"},
		{"credential_usage_snapshots", "requests"},
		{"credential_usage_snapshots", "recent_json"},
		{"usage_snapshot_days", "credential_covered"},
		{"model_prices", "cache_read_usd_per_million"},
		{"model_prices", "cache_creation_usd_per_million"},
		{"model_prices", "request_usd"},
		{"model_prices", "fast_enabled"},
		{"model_prices", "ultrafast_multiplier"},
		{"model_prices", "long_context_threshold_tokens"},
		{"app_settings", "litellm_proxy_enabled"},
		{"app_settings", "litellm_proxy_url"},
		{"app_settings", "model_request_url"},
		{"app_settings", "usage_retention_days"},
		{"app_settings", "usage_snapshot_time"},
		{"account_inspection_state", "config_json"},
		{"pool_resources", "resource_key"},
		{"pool_resources", "capabilities_json"},
		{"pool_resource_windows", "window_key"},
		{"pool_resource_windows", "forecast_total_usd"},
		{"plans", "plan_id"},
		{"plans", "resource_key"},
		{"plans", "resource_kind"},
		{"plans", "budget_mode"},
		{"plans", "window_key"},
		{"plans", "baseline_usd"},
		{"plans", "cycle_mode"},
		{"plans", "allocation_mode"},
		{"plan_members", "allocated_usd"},
		{"plan_charges", "amount_usd"},
		{"plan_logs", "delta_usd"},
		{"router_sync_settings", "sync_token"},
	}
	for _, item := range requiredColumns {
		if !testColumnExists(t, app.db, item.table, item.column) {
			t.Fatalf("%s.%s was not created", item.table, item.column)
		}
	}

	if testColumnExists(t, app.db, "usage_records", "raw_json") {
		t.Fatal("usage_records.raw_json should be split into usage_record_payloads")
	}
	if testColumnExists(t, app.db, "usage_snapshots", "aggregates_json") {
		t.Fatal("usage_snapshots.aggregates_json should be replaced by columnar columns")
	}

	var keyHashDefault string
	if err := app.db.QueryRow(`SELECT dflt_value FROM pragma_table_info('usage_records') WHERE name='api_key_hash'`).Scan(&keyHashDefault); err != nil || keyHashDefault != "''" {
		t.Fatalf("snapshot key hash default = %q, err=%v, want empty string", keyHashDefault, err)
	}

	var version int64
	if err := app.db.QueryRow(`SELECT MAX(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		t.Fatalf("query goose version: %v", err)
	}
	if version != backendMigrations.LatestVersion {
		t.Fatalf("goose version = %d, want %d", version, backendMigrations.LatestVersion)
	}

	var settingsCount, snapshotStateCount, coverageCount int
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM app_settings WHERE id = 1`).Scan(&settingsCount); err != nil || settingsCount != 1 {
		t.Fatalf("app_settings singleton count = %d, err=%v, want 1", settingsCount, err)
	}
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM usage_snapshot_state WHERE id = 1`).Scan(&snapshotStateCount); err != nil || snapshotStateCount != 1 {
		t.Fatalf("usage_snapshot_state singleton count = %d, err=%v, want 1", snapshotStateCount, err)
	}
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM credential_usage_coverage WHERE id = 1`).Scan(&coverageCount); err != nil || coverageCount != 1 {
		t.Fatalf("credential_usage_coverage singleton count = %d, err=%v, want 1", coverageCount, err)
	}

	// Re-running migrations must be a safe no-op.
	if err := app.runMigrations(context.Background()); err != nil {
		t.Fatalf("idempotent runMigrations failed: %v", err)
	}
}

func stringPtr(v string) *string {
	return &v
}

func testTableExists(t *testing.T, db *sql.DB, table string) bool {
	t.Helper()
	var name string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	return err == nil
}

func testColumnExists(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info("` + table + `")`)
	if err != nil {
		t.Fatalf("table_info(%s): %v", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			t.Fatalf("scan table_info(%s): %v", table, err)
		}
		if name == column {
			return true
		}
	}
	return false
}

func TestPlanCycleMigrationPreservesExistingRowsAndSequences(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", core.SQLiteDSN(filepath.Join(t.TempDir(), "before.sqlite"), false))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrator, err := goose.NewProvider(goose.DialectSQLite3, db, backendMigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 202611290002); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO users (id, username, password_hash, password_salt, created_at, updated_at) VALUES (3, 'member', 'hash', 'salt', '2026-11-12', '2026-11-12')`,
		`INSERT INTO plans (id, plan_id, name, resource_key, window_key, cycle_duration_seconds, created_at, updated_at) VALUES (8, 'monthly', 'Monthly', 'resource', 'monthly', 2592000, '2026-11-12', '2026-11-12')`,
		`INSERT INTO plan_members (id, plan_id, user_id, allocated_usd, used_usd, updated_at) VALUES (12, 8, 3, 10, 4, '2026-11-12')`,
		`INSERT INTO plan_charges (id, dedupe_key, plan_id, plan_member_id, user_id, amount_usd, created_at) VALUES (14, 'kept', 8, 12, 3, 4, '2026-11-12'), (30, 'deleted', 8, 12, 3, 1, '2026-11-12')`,
		`DELETE FROM plan_charges WHERE id = 30`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}

	var code string
	var duration int64
	var used, amount float64
	err = db.QueryRow(`
		SELECT p.plan_id, p.cycle_duration_seconds, m.used_usd, c.amount_usd
		FROM plans p JOIN plan_members m ON m.plan_id=p.id JOIN plan_charges c ON c.plan_member_id=m.id AND c.plan_id=p.id
		WHERE p.id=8 AND m.id=12 AND c.id=14
	`).Scan(&code, &duration, &used, &amount)
	if err != nil || code != "monthly" || duration != 0 || used != 4 || amount != 4 {
		t.Fatalf("migrated cycle and balances: %q %d %v %v (%v)", code, duration, used, amount, err)
	}
	result, err := db.Exec(`INSERT INTO plan_charges (dedupe_key, plan_id, plan_member_id, user_id, created_at) VALUES ('next', 8, 12, 3, '2026-11-12')`)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := result.LastInsertId(); err != nil || id != 31 {
		t.Fatalf("charge sequence after migration: %d (%v)", id, err)
	}
	if _, err = db.Exec("DELETE FROM plans WHERE id=8"); err != nil {
		t.Fatal(err)
	}
	var children int
	if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM plan_members)+(SELECT COUNT(*) FROM plan_charges)").Scan(&children); err != nil || children != 0 {
		t.Fatalf("cascade after migration left %d rows (%v)", children, err)
	}
}

func TestCredentialUsageSnapshotsMigrationAndBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	paths, err := core.ResolveRuntimePathsForDataDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.DBPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", core.SQLiteDSN(paths.DBPath, false))
	if err != nil {
		t.Fatal(err)
	}
	migrator, err := goose.NewProvider(goose.DialectSQLite3, db, backendMigrations.FS)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 202612010002); err != nil {
		db.Close()
		t.Fatal(err)
	}

	today, _ := defaultTodayRange()
	retainedDay := today.AddDate(0, 0, -2)
	retainedDayStr := retainedDay.Format("2006-01-02")
	archivedDayStr := today.AddDate(0, 0, -40).Format("2006-01-02")

	for _, stmt := range []string{
		`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,cache_creation_usd_per_million,source,updated_at) VALUES('openai','snapshot-model',2,2,0,0,'manual','2026-11-01T00:00:00+08:00')`,
		`INSERT INTO credential_usage_totals(provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at) VALUES('openai','idx-1','','','user@example.com',4,1,400,40,0,440,0.00088,0,'2026-10-01T00:00:00+08:00','2026-10-02T00:00:00+08:00')`,
		`INSERT INTO usage_snapshot_days(day,details_complete,updated_at) VALUES('` + archivedDayStr + `',0,'2026-11-01T00:00:00+08:00')`,
		`INSERT INTO usage_snapshot_days(day,details_complete,updated_at) VALUES('` + retainedDayStr + `',1,'2026-11-30T02:00:00+08:00')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		ts := dbTime(retainedDay.Add(time.Duration(i+1) * time.Minute))
		if _, err := db.ExecContext(ctx, `INSERT INTO usage_records(created_at,timestamp,provider,model,source,auth_index,failed,input_tokens,output_tokens,cached_tokens,total_tokens,dedupe_key,snapshot_covered) VALUES(?,?,'codex','snapshot-model','user@example.com','idx-1',?,100,10,0,110,?,1)`, ts, ts, i == 0, "mig-ret-"+string(rune('a'+i))); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		ts := dbTime(today.Add(time.Duration(i+1) * time.Minute))
		if _, err := db.ExecContext(ctx, `INSERT INTO usage_records(created_at,timestamp,provider,model,source,auth_index,failed,input_tokens,output_tokens,cached_tokens,total_tokens,dedupe_key,snapshot_covered) VALUES(?,?,'codex','snapshot-model','user@example.com','idx-1',0,100,10,0,110,?,0)`, ts, ts, "mig-today-"+string(rune('a'+i))); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}

	if _, err := migrator.Up(ctx); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if testTableExists(t, db, "credential_usage_totals") {
		db.Close()
		t.Fatal("credential_usage_totals should be dropped after migration")
	}
	var archivedCov, retainedCov bool
	if err := db.QueryRowContext(ctx, `SELECT credential_covered FROM usage_snapshot_days WHERE day=?`, archivedDayStr).Scan(&archivedCov); err != nil || !archivedCov {
		db.Close()
		t.Fatalf("archived day credential_covered=%v err=%v want true", archivedCov, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT credential_covered FROM usage_snapshot_days WHERE day=?`, retainedDayStr).Scan(&retainedCov); err != nil || retainedCov {
		db.Close()
		t.Fatalf("retained covered day credential_covered=%v err=%v want false", retainedCov, err)
	}
	db.Close()

	// Open app without background runner: loadCredentialUsage must be exact even BEFORE backfill.
	a, err := NewWithOptions(ctx, NewOptions{DataDir: dataDir, RequireReady: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	itemsPre := []credentialItem{{Name: "one.json", AuthIndex: "idx-1", Provider: "codex", Account: "user@example.com"}}
	if _, err := a.loadCredentialUsage(ctx, itemsPre); err != nil {
		t.Fatal(err)
	}
	if itemsPre[0].Stats.Requests != 4+5+2 || len(itemsPre[0].Stats.Recent) != 7 {
		t.Fatalf("pre-backfill stats=%+v want requests=11 recent=7", itemsPre[0].Stats)
	}

	// Run backfill twice to confirm idempotency.
	if err := a.Usage().BackfillCredentialSnapshots(ctx, today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.Usage().BackfillCredentialSnapshots(ctx, today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRowContext(ctx, `SELECT credential_covered FROM usage_snapshot_days WHERE day=?`, retainedDayStr).Scan(&retainedCov); err != nil || !retainedCov {
		t.Fatalf("post-backfill credential_covered=%v err=%v want true", retainedCov, err)
	}

	itemsPost := []credentialItem{{Name: "one.json", AuthIndex: "idx-1", Provider: "codex", Account: "user@example.com"}}
	if _, err := a.loadCredentialUsage(ctx, itemsPost); err != nil {
		t.Fatal(err)
	}
	if itemsPost[0].Stats.Requests != itemsPre[0].Stats.Requests || itemsPost[0].Stats.Failed != itemsPre[0].Stats.Failed || len(itemsPost[0].Stats.Recent) != len(itemsPre[0].Stats.Recent) {
		t.Fatalf("post-backfill mismatch: pre=%+v post=%+v", itemsPre[0].Stats, itemsPost[0].Stats)
	}
}
