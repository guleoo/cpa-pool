package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	backendMigrations "cpa-pool/backend/migrations"

	_ "modernc.org/sqlite"
)

var (
	ErrDatabaseNotInitialized = errors.New("database is not initialized")
	ErrDatabaseNeedsMigration = errors.New("database needs migration")
	ErrDatabaseTooNew         = errors.New("database migration version is newer than this application")
	ErrAppSettingsMissing     = errors.New("app settings row is missing")
)

type NewOptions struct {
	Migrate         bool
	RequireReady    bool
	StartBackground bool
	DataDir         string
	FrontendDist    string
}

type RuntimePaths struct {
	RepoRoot string
	DataDir  string
	DBDir    string
	DBPath   string
}

type MigrationReport struct {
	DBPath          string
	PreviousVersion int64
	CurrentVersion  int64
	TargetVersion   int64
}

type StartupCheck struct {
	DBPath         string
	CurrentVersion int64
	TargetVersion  int64
}

func Migrate(ctx context.Context) (MigrationReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := ResolveRuntimePaths()
	if err != nil {
		return MigrationReport{}, err
	}
	db, err := OpenRuntimeDB(paths, false)
	if err != nil {
		return MigrationReport{}, err
	}
	defer db.Close()

	before, err := CurrentMigrationVersion(ctx, db)
	if err != nil && !errors.Is(err, ErrDatabaseNotInitialized) {
		return MigrationReport{DBPath: paths.DBPath, TargetVersion: backendMigrations.LatestVersion}, err
	}
	if err := RunMigrations(ctx, db); err != nil {
		return MigrationReport{DBPath: paths.DBPath, PreviousVersion: before, TargetVersion: backendMigrations.LatestVersion}, err
	}
	after, err := CurrentMigrationVersion(ctx, db)
	if err != nil {
		return MigrationReport{DBPath: paths.DBPath, PreviousVersion: before, TargetVersion: backendMigrations.LatestVersion}, err
	}
	return MigrationReport{
		DBPath:          paths.DBPath,
		PreviousVersion: before,
		CurrentVersion:  after,
		TargetVersion:   backendMigrations.LatestVersion,
	}, nil
}

func CheckStartup(ctx context.Context) (StartupCheck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := ResolveRuntimePaths()
	if err != nil {
		return StartupCheck{}, err
	}
	return CheckStartupPaths(ctx, paths)
}

func ResolveRuntimePaths() (RuntimePaths, error) {
	return ResolveRuntimePathsForDataDir("")
}

func ResolveRuntimePathsForDataDir(overrideDataDir string) (RuntimePaths, error) {
	repoRoot, err := DetectRepoRoot()
	if err != nil {
		return RuntimePaths{}, err
	}
	dataDir := strings.TrimSpace(overrideDataDir)
	if dataDir == "" {
		dataDir = EnvWithFallbacks("CPA_POOL_DATA_DIR", "CPA_HELPER_NEXT_DATA_DIR", "CPA_HELPER_DATA_DIR")
	}
	if dataDir == "" {
		dataDir = filepath.Join(repoRoot, "data")
	} else if absDataDir, err := filepath.Abs(dataDir); err == nil {
		dataDir = absDataDir
	}
	dbDir := filepath.Join(dataDir, "db")
	dbPath := filepath.Join(dbDir, DefaultDBFileName)
	return RuntimePaths{
		RepoRoot: repoRoot,
		DataDir:  dataDir,
		DBDir:    dbDir,
		DBPath:   dbPath,
	}, nil
}

func DetectRepoRoot() (string, error) {
	if root := EnvWithFallbacks("CPA_POOL_REPO_ROOT", "CPA_HELPER_NEXT_REPO_ROOT", "CPA_HELPER_REPO_ROOT"); root != "" {
		return filepath.Abs(root)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	executablePath, _ := os.Executable()
	return DetectRepoRootFrom(cwd, executablePath)
}

func DetectRepoRootFrom(cwd, executablePath string) (string, error) {
	if root, ok := FindProjectRoot(cwd); ok {
		return root, nil
	}
	if executablePath != "" {
		executableDir := filepath.Dir(executablePath)
		if root, ok := FindProjectRoot(executableDir); ok {
			return root, nil
		}
		return filepath.Abs(executableDir)
	}
	return filepath.Abs(cwd)
}

func FindProjectRoot(start string) (string, bool) {
	current, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	for {
		if isProjectRoot(current) {
			return current, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

func isProjectRoot(path string) bool {
	if _, err := os.Stat(filepath.Join(path, "frontend")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(path, "backend")); err != nil {
		return false
	}
	return true
}

func FrontendDistDir(repoRoot string) (string, bool) {
	if value := EnvWithFallbacks("CPA_POOL_FRONTEND_DIST", "CPA_HELPER_NEXT_FRONTEND_DIST", "CPA_HELPER_FRONTEND_DIST"); value != "" {
		return value, true
	}
	return filepath.Join(repoRoot, "frontend", "dist"), false
}

func EnvWithFallback(primary, legacy string) string {
	return EnvWithFallbacks(primary, legacy)
}

func EnvWithFallbacks(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func OpenRuntimeDB(paths RuntimePaths, readOnly bool) (*sql.DB, error) {
	if readOnly {
		if _, err := os.Stat(paths.DBPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: SQLite database file is missing; run `cpa-pool migrate`", ErrDatabaseNotInitialized)
			}
			return nil, err
		}
	} else if err := os.MkdirAll(paths.DBDir, 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", SQLiteDSN(paths.DBPath, readOnly))
	if err != nil {
		return nil, err
	}
	if readOnly {
		db.SetMaxOpenConns(2)
		db.SetMaxIdleConns(2)
	} else {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	}
	return db, nil
}

func SQLiteDSN(dbPath string, readOnly bool) string {
	if absPath, err := filepath.Abs(dbPath); err == nil {
		dbPath = absPath
	}
	// Keep page cache modest (~4MB per connection) and disable mmap to stay well under 100MB RSS on low-spec hosts.
	const commonPragmas = "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-4000)&_pragma=mmap_size(0)"
	if readOnly {
		u := url.URL{
			Scheme:   "file",
			Path:     filepath.ToSlash(dbPath),
			RawQuery: "mode=ro&" + commonPragmas,
		}
		return u.String()
	}
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(dbPath),
		RawQuery: commonPragmas + "&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint(1000)",
	}
	return u.String()
}

func CheckStartupPaths(ctx context.Context, paths RuntimePaths) (StartupCheck, error) {
	db, err := OpenRuntimeDB(paths, true)
	if err != nil {
		return StartupCheck{DBPath: paths.DBPath, TargetVersion: backendMigrations.LatestVersion}, err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return StartupCheck{DBPath: paths.DBPath, TargetVersion: backendMigrations.LatestVersion}, err
	}
	return CheckDatabaseReady(ctx, db, paths.DBPath)
}

func CheckDatabaseReady(ctx context.Context, db *sql.DB, dbPath string) (StartupCheck, error) {
	current, err := CurrentMigrationVersion(ctx, db)
	report := StartupCheck{
		DBPath:         dbPath,
		CurrentVersion: current,
		TargetVersion:  backendMigrations.LatestVersion,
	}
	if err != nil {
		return report, err
	}
	if current < backendMigrations.LatestVersion {
		return report, fmt.Errorf("%w: current version %d, target version %d; run `cpa-pool migrate`", ErrDatabaseNeedsMigration, current, backendMigrations.LatestVersion)
	}
	if current > backendMigrations.LatestVersion {
		return report, fmt.Errorf("%w: current version %d, target version %d", ErrDatabaseTooNew, current, backendMigrations.LatestVersion)
	}
	if err := RequireSchemaShape(ctx, db); err != nil {
		return report, err
	}
	if err := requireAppSettingsRow(ctx, db); err != nil {
		return report, err
	}
	return report, nil
}

func CurrentMigrationVersion(ctx context.Context, db *sql.DB) (int64, error) {
	var version sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version_id) FROM goose_db_version`).Scan(&version); err != nil {
		if strings.Contains(err.Error(), "no such table: goose_db_version") {
			return 0, fmt.Errorf("%w: goose_db_version table is missing", ErrDatabaseNotInitialized)
		}
		return 0, err
	}
	if !version.Valid || version.Int64 <= 0 {
		return 0, ErrDatabaseNotInitialized
	}
	return version.Int64, nil
}

func RequireSchemaShape(ctx context.Context, db *sql.DB) error {
	required := []struct {
		table  string
		column string
	}{
		{"app_settings", "session_secret"},
		{"app_settings", "usage_retention_days"},
		{"app_settings", "usage_snapshot_time"},
		{"usage_snapshots", "requests"},
		{"usage_snapshots", "cost_usd"},
		{"usage_snapshots", "endpoint"},
		{"usage_record_payloads", "raw_json"},
		{"usage_archive_dedup", "dedupe_key"},
		{"usage_archive_dedup", "credential_accounted"},
		{"usage_archive_dedup", "credential_legacy"},
		{"credential_usage_snapshots", "day"},
		{"credential_usage_snapshots", "requests"},
		{"credential_usage_snapshots", "recent_json"},
		{"credential_usage_coverage", "legacy_requests"},
		{"usage_snapshot_days", "credential_covered"},
		{"usage_snapshot_state", "last_run_day"},
		{"usage_records", "api_key_hash"},
		{"usage_records", "snapshot_covered"},
		{"usage_records", "quota_settled"},
		{"usage_records", "service_tier"},
		{"usage_records", "auth_type"},
		{"usage_records", "plan_id"},
		{"usage_snapshots", "plan_id"},
		{"usage_snapshot_days", "details_complete"},
		{"users", "username"},
		{"usage_records", "dedupe_key"},
		{"usage_records", "ttft_ms"},
		{"model_prices", "input_usd_per_million"},
		{"model_prices", "long_context_threshold_tokens"},
		{"model_prices", "fast_enabled"},
		{"model_prices", "long_context_input_usd_per_million"},
		{"model_prices", "long_context_output_usd_per_million"},
		{"model_prices", "long_context_cache_read_usd_per_million"},
		{"model_prices", "long_context_cache_creation_usd_per_million"},
		{"model_prices", "fast_input_usd_per_million"},
		{"model_prices", "fast_output_usd_per_million"},
		{"model_prices", "fast_cache_read_usd_per_million"},
		{"model_prices", "fast_cache_creation_usd_per_million"},
		{"api_key_quotas", "started_at"},
		{"api_key_quota_hashes", "quota_id"},
		{"api_key_quota_charges", "dedupe_key"},
		{"account_inspection_state", "config_json"},
		{"pool_resources", "resource_key"},
		{"pool_resources", "route_provider"},
		{"pool_resources", "capabilities_json"},
		{"pool_resource_windows", "window_key"},
		{"pool_resource_windows", "forecast_total_usd"},
		{"pool_resource_windows", "forecast_state_json"},
		{"plans", "plan_id"},
		{"plans", "resource_key"},
		{"plans", "budget_mode"},
		{"plans", "window_key"},
		{"plan_members", "allocated_usd"},
		{"plan_charges", "amount_usd"},
		{"plan_logs", "action"},
		{"router_sync_settings", "sync_token"},
	}
	for _, item := range required {
		ok, err := ColumnExists(ctx, db, item.table, item.column)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: missing schema column %s.%s; run `cpa-pool migrate`", ErrDatabaseNeedsMigration, item.table, item.column)
		}
	}
	return nil
}

func ColumnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return false, nil
}

func requireAppSettingsRow(ctx context.Context, db *sql.DB) error {
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_settings WHERE id = 1`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: app_settings id=1 is missing; run `cpa-pool migrate`", ErrAppSettingsMissing)
	}
	return nil
}
