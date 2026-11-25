package app

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	backendMigrations "cpa-helper/backend/migrations"
	"github.com/pressly/goose/v3"
)

func TestSnapshotEndpointMigrationPreservesExistingTotals(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "upgrade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(backendMigrations.FS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpToContext(ctx, db, ".", 202611170001); err != nil {
		t.Fatal(err)
	}
	payload := `[{"Failed":false,"Requests":17,"Total":1234,"Cost":1.2345,"Description":"old key"}]`
	if _, err := db.Exec(`INSERT INTO usage_snapshots(id,day,usage_username,api_key_hash,provider,model,aggregates_json,updated_at)VALUES(42,'2026-11-09','member','key-hash','openai','test-model',?,'2026-11-17T02:00:00+08:00')`, payload); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_archive_dedup VALUES('old-request')`); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		t.Fatal(err)
	}
	var id int
	var endpoint, stored string
	if err := db.QueryRow(`SELECT id,endpoint,aggregates_json FROM usage_snapshots`).Scan(&id, &endpoint, &stored); err != nil {
		t.Fatal(err)
	}
	if id != 42 || endpoint != "" || stored != payload {
		t.Fatal("old snapshot was altered", id, endpoint, stored)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM usage_archive_dedup WHERE dedupe_key='old-request'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("replay protection lost", count, err)
	}
	insert := `INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,aggregates_json,updated_at)VALUES('2026-11-09','member','key-hash','openai','test-model','/v1/responses',?,'2026-11-17T02:00:00+08:00')`
	if _, err := db.Exec(insert, payload); err != nil {
		t.Fatal("sixth dimension not available", err)
	}
	if _, err := db.Exec(insert, payload); err == nil {
		t.Fatal("duplicate six-dimensional snapshot accepted")
	}
	if err := db.QueryRow(`SELECT count(*) FROM usage_snapshots`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
}
