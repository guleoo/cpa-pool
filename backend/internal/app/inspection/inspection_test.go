package inspection

import (
	"context"
	"path/filepath"
	"testing"

	"cpa-pool/backend/internal/app/core"
)

func TestSaveConfigImmediatelySyncsRowManagedAndThresholds(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	paths := core.RuntimePaths{
		DataDir: dir,
		DBDir:   dir,
		DBPath:  filepath.Join(dir, "inspection_test.sqlite3"),
	}
	db, err := core.OpenRuntimeDB(paths, false)
	if err != nil {
		t.Fatalf("OpenRuntimeDB: %v", err)
	}
	defer db.Close()

	rt := &core.Runtime{DB: db, DBPath: paths.DBPath, DataDir: paths.DataDir}
	if err := rt.RunMigrations(ctx); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	svc := NewService(rt, Deps{})
	runner := NewAccountInspectionRunner(svc)
	ident := InspectionIdentity{
		ID:        "cred-1",
		AuthIndex: "idx-1",
		Name:      "cred-1.json",
		Email:     "cred-1@example.com",
	}
	runner.rows = []InspectionRow{
		{
			Identity:          ident,
			Provider:          "codex",
			Account:           ident.Email,
			Managed:           true,
			FiveHourThreshold: 5,
			WeeklyThreshold:   5,
			Status:            "可用",
		},
	}

	managedFalse := false
	customFive := 12.5
	nextCfg := defaultInspectionConfig()
	nextCfg.Enabled = true
	nextCfg.Overrides[ident.AuthIndex] = InspectionOverride{
		Identity: ident,
		Managed:  &managedFalse,
		FiveHour: &customFive,
	}

	state, err := runner.SaveConfig(ctx, nextCfg)
	if err != nil {
		t.Fatalf("SaveConfig(disable managed): %v", err)
	}
	if len(state.Rows) != 1 {
		t.Fatalf("rows len = %d, want 1", len(state.Rows))
	}
	if state.Rows[0].Managed {
		t.Fatalf("expected row.Managed=false immediately after SaveConfig, got true")
	}
	if state.Rows[0].FiveHourThreshold != customFive {
		t.Fatalf("expected row.FiveHourThreshold=%.1f, got %.1f", customFive, state.Rows[0].FiveHourThreshold)
	}

	// Re-enable managed by removing the override.
	delete(nextCfg.Overrides, ident.AuthIndex)
	state, err = runner.SaveConfig(ctx, nextCfg)
	if err != nil {
		t.Fatalf("SaveConfig(enable managed): %v", err)
	}
	if !state.Rows[0].Managed {
		t.Fatalf("expected row.Managed=true immediately after clearing override, got false")
	}
	if state.Rows[0].FiveHourThreshold != nextCfg.FiveHour {
		t.Fatalf("expected row.FiveHourThreshold=%.1f, got %.1f", nextCfg.FiveHour, state.Rows[0].FiveHourThreshold)
	}
}
