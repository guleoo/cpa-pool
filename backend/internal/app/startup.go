package app

import (
	"context"
	"database/sql"

	"cpa-pool/backend/internal/app/core"
)

var (
	ErrDatabaseNotInitialized = core.ErrDatabaseNotInitialized
	ErrDatabaseNeedsMigration = core.ErrDatabaseNeedsMigration
	ErrDatabaseTooNew         = core.ErrDatabaseTooNew
	ErrAppSettingsMissing     = core.ErrAppSettingsMissing
)

type (
	NewOptions      = core.NewOptions
	RuntimePaths    = core.RuntimePaths
	MigrationReport = core.MigrationReport
	StartupCheck    = core.StartupCheck
)

const (
	defaultDBFileName = core.DefaultDBFileName
	legacyDBFileName  = core.LegacyDBFileName
)

func Migrate(ctx context.Context) (MigrationReport, error) {
	return core.Migrate(ctx)
}

func CheckStartup(ctx context.Context) (StartupCheck, error) {
	return core.CheckStartup(ctx)
}

func (a *App) Readiness(ctx context.Context) (StartupCheck, error) {
	return a.runtime().Readiness(ctx)
}

func resolveRuntimePaths() (RuntimePaths, error) {
	return core.ResolveRuntimePaths()
}

func openRuntimeDB(paths RuntimePaths, readOnly bool) (*sql.DB, error) {
	return core.OpenRuntimeDB(paths, readOnly)
}

func checkDatabaseReady(ctx context.Context, db *sql.DB, dbPath string) (StartupCheck, error) {
	return core.CheckDatabaseReady(ctx, db, dbPath)
}

func currentMigrationVersion(ctx context.Context, db *sql.DB) (int64, error) {
	return core.CurrentMigrationVersion(ctx, db)
}

func columnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	return core.ColumnExists(ctx, db, table, column)
}

func requireSchemaShape(ctx context.Context, db *sql.DB) error {
	return core.RequireSchemaShape(ctx, db)
}
