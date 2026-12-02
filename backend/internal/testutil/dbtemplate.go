package testutil

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cpa-pool/backend/internal/app/core"
)

var (
	migratedTemplateOnce  sync.Once
	migratedTemplateBytes []byte
	migratedTemplateErr   error
)

func loadMigratedTemplate() ([]byte, error) {
	migratedTemplateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cpa-pool-db-template-*")
		if err != nil {
			migratedTemplateErr = err
			return
		}
		defer os.RemoveAll(dir)

		paths := core.RuntimePaths{
			RepoRoot: dir,
			DataDir:  dir,
			DBDir:    filepath.Join(dir, "db"),
			DBPath:   filepath.Join(dir, "db", core.DefaultDBFileName),
		}
		db, err := core.OpenRuntimeDB(paths, false)
		if err != nil {
			migratedTemplateErr = err
			return
		}
		ctx := context.Background()
		if err := core.RunMigrations(ctx, db); err != nil {
			_ = db.Close()
			migratedTemplateErr = err
			return
		}
		// Flush WAL pages into the main SQLite file so copying a single file
		// yields a complete, self-contained migrated database.
		if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			_ = db.Close()
			migratedTemplateErr = err
			return
		}
		if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=DELETE`); err != nil {
			_ = db.Close()
			migratedTemplateErr = err
			return
		}
		if err := db.Close(); err != nil {
			migratedTemplateErr = err
			return
		}
		raw, err := os.ReadFile(paths.DBPath)
		if err != nil {
			migratedTemplateErr = err
			return
		}
		migratedTemplateBytes = raw
	})
	return migratedTemplateBytes, migratedTemplateErr
}

// SeedMigratedDB writes a fresh copy of the pre-migrated SQLite database into
// dataDir/db/cpa_pool.sqlite3 and returns the corresponding RuntimePaths.
func SeedMigratedDB(t testing.TB, dataDir string) core.RuntimePaths {
	t.Helper()
	raw, err := loadMigratedTemplate()
	if err != nil {
		t.Fatalf("build migrated DB template: %v", err)
	}
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("mkdir db dir: %v", err)
	}
	dbPath := filepath.Join(dbDir, core.DefaultDBFileName)
	if err := os.WriteFile(dbPath, raw, 0o600); err != nil {
		t.Fatalf("write seeded DB: %v", err)
	}
	return core.RuntimePaths{
		RepoRoot: dataDir,
		DataDir:  dataDir,
		DBDir:    dbDir,
		DBPath:   dbPath,
	}
}
