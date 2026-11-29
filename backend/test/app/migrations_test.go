package apptest

import (
	"context"
	"database/sql"
	"testing"

	backendMigrations "cpa-pool/backend/migrations"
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
		"credential_usage_totals",
		"credential_usage_coverage",
	}
	for _, table := range requiredTables {
		if !testTableExists(t, app.db, table) {
			t.Fatalf("baseline table %s was not created", table)
		}
	}
	for _, legacyTable := range []string{"codex_window_forecasts", "user_quota_charges", "user_card_shop_favorites"} {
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
		{"model_prices", "cache_read_usd_per_million"},
		{"model_prices", "cache_creation_usd_per_million"},
		{"model_prices", "request_usd"},
		{"model_prices", "fast_enabled"},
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
