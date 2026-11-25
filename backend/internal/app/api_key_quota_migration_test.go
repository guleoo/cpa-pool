package app

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	backendMigrations "cpa-helper/backend/migrations"
	"github.com/pressly/goose/v3"
)

func TestAPIKeyQuotaMigrationLeavesExistingKeysUnlimited(t *testing.T) {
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
	if err = goose.UpToContext(ctx, db, ".", 202611170002); err != nil {
		t.Fatal(err)
	}
	now := dbTime(time.Now())
	if _, err = db.Exec(`INSERT INTO users(id,username,created_at,updated_at)VALUES(1,'existing',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	hash := hashAPIKey("existing-key")
	if _, err = db.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at)VALUES(?,1,'existing-key','original',?,?)`, hash, now, now); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpContext(ctx, db, "."); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db}
	s, err := a.apiKeyQuotaStatus(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if s.LimitUSD != nil || s.StartedAt != nil || s.UsedUSD != 0 || s.Exhausted {
		t.Fatalf("migration imposed a cap or historical charges: %+v", s)
	}
	var raw, description, id string
	if err = db.QueryRow(`SELECT k.api_key,k.description,h.quota_id FROM user_api_keys k JOIN api_key_quota_hashes h ON h.api_key_hash=k.api_key_hash WHERE k.api_key_hash=?`, hash).Scan(&raw, &description, &id); err != nil {
		t.Fatal(err)
	}
	if raw != "existing-key" || description != "original" || id != hash {
		t.Fatal("existing binding changed")
	}
}
