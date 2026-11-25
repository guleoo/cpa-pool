package app

import (
	"context"
	backendMigrations "cpa-helper/backend/migrations"
	"database/sql"
	"github.com/pressly/goose/v3"
	"path/filepath"
	"testing"
)

func TestPricingModesMigrationPreservesExistingRatesWithoutNewTables(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "upgrade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(backendMigrations.FS)
	if err = goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpToContext(ctx, db, ".", 202611170004); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,cache_creation_usd_per_million,source,auto_synced,updated_at)VALUES('openai','existing-model',1.25,10,0.125,2,'manual',0,'2026-11-17T00:00:00+08:00')`); err != nil {
		t.Fatal(err)
	}
	var before int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpToContext(ctx, db, ".", 202611170005); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db}
	prices, err := a.listPrices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(prices) != 1 {
		t.Fatal(prices)
	}
	p := prices[0]
	if p.InputUSDPerMillion != 1.25 || p.OutputUSDPerMillion != 10 || p.CacheReadUSDPerMillion != 0.125 || p.CacheCreationUSDPerMillion != 2 || p.Source != "manual" || p.FastEnabled || p.LongContextThresholdTokens != nil || p.FastInputUSDPerMillion != nil || p.LongContextOutputUSDPerMillion != nil {
		t.Fatalf("migration changed original rates or enabled a mode: %+v", p)
	}
	var after int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("mode migration added tables: before=%d after=%d", before, after)
	}
}
