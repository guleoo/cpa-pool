package apptest

import (
	"context"
	"os"
	"testing"

	"cpa-pool/backend/internal/security"
	"cpa-pool/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	restore := security.SetPasswordHashIterationsForTesting(1)
	code := m.Run()
	restore()
	os.Exit(code)
}

func newTestApp(t *testing.T, opts ...NewOptions) *App {
	t.Helper()
	dataDir := t.TempDir()
	return newTestAppInDir(t, dataDir, opts...)
}

func newTestAppInDir(t *testing.T, dataDir string, opts ...NewOptions) *App {
	t.Helper()
	testutil.SeedMigratedDB(t, dataDir)
	var opt NewOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	opt.DataDir = dataDir
	opt.Migrate = false
	app, err := NewWithOptions(context.Background(), opt)
	if err != nil {
		t.Fatalf("newTestApp failed: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}
