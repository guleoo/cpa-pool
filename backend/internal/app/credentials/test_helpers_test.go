package credentials

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/pool"
)

func newTestCredentialsService(t *testing.T, remote http.HandlerFunc) (*Service, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	paths := core.RuntimePaths{
		RepoRoot: dir,
		DataDir:  dir,
		DBDir:    filepath.Join(dir, "db"),
		DBPath:   filepath.Join(dir, "db", core.DefaultDBFileName),
	}
	db, err := core.OpenRuntimeDB(paths, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.RunMigrations(context.Background(), db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	rt := &core.Runtime{
		DB:             db,
		DBPath:         paths.DBPath,
		RepoRoot:       paths.RepoRoot,
		DataDir:        paths.DataDir,
		PoolReg:        pool.NewDefaultRegistry(),
		ParseAuthFiles: ParseRawAuthFilesPayload,
	}
	if readDB, readErr := core.OpenRuntimeDB(paths, true); readErr == nil {
		rt.ReadDB = readDB
	}
	t.Cleanup(func() { rt.CloseDB() })

	server := httptest.NewServer(remote)
	t.Cleanup(server.Close)

	cfg, err := rt.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Collector.CLIProxyURL = server.URL
	cfg.Collector.ManagementKey = "test-management-key"
	cfg.Collector.Enabled = false
	if err := rt.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	pricingSvc := pricing.NewService(rt, pricing.Deps{})
	svc := NewService(rt, Deps{Pricing: pricingSvc})
	t.Cleanup(func() { svc.Close() })
	return svc, server
}

func testTimeNow() time.Time { return time.Now() }
