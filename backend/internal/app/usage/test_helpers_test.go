package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cpa-pool/backend/internal/app/auth"
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/pool"
)

func newTestUsageService(t *testing.T) *Service {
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
		ParseAuthFiles: credentials.ParseRawAuthFilesPayload,
	}
	if readDB, readErr := core.OpenRuntimeDB(paths, true); readErr == nil {
		rt.ReadDB = readDB
	}
	t.Cleanup(func() { rt.CloseDB() })

	authSvc := auth.NewService(rt, auth.Deps{})
	pricingSvc := pricing.NewService(rt, pricing.Deps{})
	credSvc := credentials.NewService(rt, credentials.Deps{Pricing: pricingSvc})
	t.Cleanup(func() { credSvc.Close() })

	loadAllUsers := func(ctx context.Context) ([]core.UserRecord, error) {
		rows, err := rt.ReadConn().QueryContext(ctx, `SELECT id, username, is_admin, nickname FROM users`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []core.UserRecord
		for rows.Next() {
			var u core.UserRecord
			if err := rows.Scan(&u.ID, &u.Username, &u.IsAdmin, &u.Nickname); err != nil {
				return nil, err
			}
			out = append(out, u)
		}
		return out, rows.Err()
	}
	getUser := func(ctx context.Context, id int) (core.UserRecord, error) {
		var u core.UserRecord
		err := rt.ReadConn().QueryRowContext(ctx, `SELECT id, username, is_admin, nickname FROM users WHERE id = ?`, id).Scan(&u.ID, &u.Username, &u.IsAdmin, &u.Nickname)
		if err == sql.ErrNoRows {
			return core.UserRecord{}, core.NotFoundError("用户不存在")
		}
		return u, err
	}
	displayUser := func(u core.UserRecord) string {
		if strings.TrimSpace(u.Nickname) != "" {
			return strings.TrimSpace(u.Nickname)
		}
		return u.Username
	}
	noopCharge := func(context.Context, core.UsageRecord, *map[[2]string]pricing.ModelPrice) error { return nil }

	return NewService(rt, Deps{
		Auth:                             authSvc,
		Pricing:                          pricingSvc,
		Credentials:                      credSvc,
		AllUsers:                         loadAllUsers,
		GetUser:                          getUser,
		DisplayUserName:                  displayUser,
		ApplyQuotaChargeWithPrices:       noopCharge,
		ApplyAPIKeyQuotaChargeWithPrices: noopCharge,
		SettleUsageAfterInsertWithPrices: noopCharge,
	})
}

func newSnapshotTestApp(t *testing.T) *Service {
	t.Helper()
	s := newTestUsageService(t)
	now := core.DBTime(time.Now())
	if _, err := s.rt.DB.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES ('snapshot-member',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sk-snapshot-one", "sk-snapshot-two"} {
		if _, err := s.rt.DB.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES (?,1,?,?,?,?)`, core.HashAPIKey(key), key, strings.TrimPrefix(key, "sk-"), now, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.rt.DB.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,updated_at) VALUES ('openai','snapshot-model',2,2,?),('codex','snapshot-model',2,2,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	return s
}

func snapshotTestTime(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

func snapshotMessage(id, key, provider, at string, failed bool) []byte {
	raw, _ := json.Marshal(map[string]any{"request_id": id, "api_key": key, "provider": provider, "model": "snapshot-model", "timestamp": at, "failed": failed, "input_tokens": 100, "output_tokens": 10, "total_tokens": 110, "ttft_ms": 50})
	return raw
}

func saveSnapshotMessage(t *testing.T, a *Service, raw []byte) core.UsageRecord {
	t.Helper()
	r, created, err := a.saveUsageMessage(context.Background(), raw)
	if err != nil || !created {
		t.Fatalf("save created=%v err=%v", created, err)
	}
	return r
}

func snapshotCount(t *testing.T, a *Service, table string) int {
	t.Helper()
	var n int
	if err := a.rt.DB.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
