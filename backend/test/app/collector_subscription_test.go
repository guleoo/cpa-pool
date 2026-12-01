package apptest

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func usageCount(a *App) int {
	var count int
	_ = a.db.QueryRow(`SELECT COUNT(*) FROM usage_records`).Scan(&count)
	return count
}

func subscriptionPayload(id string) string {
	raw, _ := json.Marshal(map[string]any{
		"request_id":    id,
		"api_key":       "sk-snapshot-one",
		"provider":      "openai",
		"model":         "snapshot-model",
		"timestamp":     time.Now().Format(time.RFC3339Nano),
		"input_tokens":  500000,
		"output_tokens": 500000,
		"total_tokens":  1000000,
	})
	return string(raw)
}

func TestCollectorPendingRecoversSQLFailuresAndIdempotentCharges(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	now := dbTime(time.Now().Add(-time.Minute))
	keyHash := hashAPIKey("sk-snapshot-one")
	if _, err := a.db.Exec(`INSERT INTO api_key_quotas(id,limit_usd,started_at) VALUES('spool-quota',5,?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,'spool-quota')`, keyHash); err != nil {
		t.Fatal(err)
	}
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	spoolPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "spool-plan",
		Name:                 "Spool Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          10,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 7 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: 1, FixedBalanceUSD: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := NewCollectorRunner(a)
	r.SetEnabled(true)
	if err := r.Spool().Prepare(); err != nil {
		t.Fatal(err)
	}
	failed := []byte(subscriptionPayload("retry-after-write"))
	good := []byte(subscriptionPayload("save-later-record"))
	norm, err := normalizeUsage(failed)
	if err != nil {
		t.Fatal(err)
	}
	trigger := `CREATE TRIGGER deny_charge BEFORE INSERT ON api_key_quota_charges WHEN NEW.dedupe_key=` + strconv.Quote(norm.DedupeKey) + ` BEGIN SELECT RAISE(ABORT,'injected billing failure'); END`
	if _, err := a.db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	for _, payload := range [][]byte{failed, good} {
		if err := r.Spool().Put(payload); err != nil {
			t.Fatal(err)
		}
	}
	cfg := CollectorConfig{Enabled: true, RetryIntervalSeconds: 1}
	r.DrainPending(ctx, cfg, newPendingUsageAttempts())
	files, err := r.Spool().List()
	if err != nil || len(files) != 1 || usageCount(a) != 2 {
		t.Fatalf("failed file must remain while later records are saved: files=%v rows=%d err=%v", files, usageCount(a), err)
	}
	state, _ := a.collectorState(ctx)
	if state.LastError == nil || !strings.Contains(*state.LastError, "injected billing failure") {
		t.Fatalf("ingest error hidden: %+v", state)
	}
	r.SetIssue(ctx, "connection", nil)
	state, _ = a.collectorState(ctx)
	if state.LastError == nil {
		t.Fatal("connection success cleared ingestion failure")
	}
	if _, err := a.db.Exec(`DROP TRIGGER deny_charge`); err != nil {
		t.Fatal(err)
	}
	restarted := NewCollectorRunner(a)
	restarted.SetEnabled(true)
	if err := restarted.Spool().Prepare(); err != nil {
		t.Fatal(err)
	}
	restarted.DrainPending(ctx, cfg, newPendingUsageAttempts())
	if err := restarted.Spool().Put(good); err != nil {
		t.Fatal(err)
	}
	restarted.DrainPending(ctx, cfg, newPendingUsageAttempts())
	var keyUsed, planUsed float64
	var keyCharges, planCharges int
	a.db.QueryRow(`SELECT used_usd FROM api_key_quotas WHERE id='spool-quota'`).Scan(&keyUsed)
	a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, spoolPlan.ID).Scan(&planUsed)
	a.db.QueryRow(`SELECT count(*) FROM api_key_quota_charges`).Scan(&keyCharges)
	a.db.QueryRow(`SELECT count(*) FROM plan_charges WHERE plan_id=?`, spoolPlan.ID).Scan(&planCharges)
	if keyUsed != 4 || planUsed != 4 || keyCharges != 2 || planCharges != 2 || usageCount(a) != 2 {
		t.Fatalf("replay changed billing key=%v planUsed=%v keyCharges=%d planCharges=%d rows=%d", keyUsed, planUsed, keyCharges, planCharges, usageCount(a))
	}
	files, _ = restarted.Spool().List()
	state, _ = a.collectorState(ctx)
	if len(files) != 0 || state.LastError != nil {
		t.Fatalf("recovery did not clear acknowledged inbox/error: files=%v state=%+v", files, state)
	}
}
