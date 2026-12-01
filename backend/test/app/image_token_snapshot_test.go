package apptest

import (
	"context"
	"math"
	"testing"
)

func TestImageTokenBillingFreezesAtArchiveAndDoesNotRecharge(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	_, err := a.db.Exec(`INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,updated_at) VALUES('openai','gpt-image-2',5,30,1.25,?)`, dbTime(snapshotTestTime("2026-11-17T02:00:00+08:00")))
	if err != nil {
		t.Fatal(err)
	}
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	imgPlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "image-plan",
		Name:                 "Image Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: 1, FixedBalanceUSD: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"timestamp":"2026-11-09T12:00:00+08:00","api_key":"sk-snapshot-one","provider":"openai","model":"gpt-image-2","endpoint":"/v1/images/generations","input_tokens":1000000,"cached_tokens":200000,"output_tokens":1000000,"total_tokens":2000000,"request_id":"image-token-archive"}`)
	record, created, err := a.saveUsageMessage(ctx, raw)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	prices, err := a.priceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	amount, unpriced := recordCost(record, prices)
	// 800k uncached input * $5 + 200k cached input * $1.25 + 1M output * $30.
	if unpriced || amount != 34.25 {
		t.Fatalf("detail charge=%v unpriced=%v", amount, unpriced)
	}
	var used float64
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, imgPlan.ID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if math.Abs(used-34.25) > 1e-6 {
		t.Fatal(used)
	}
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 {
		t.Fatal("image request not archived")
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=50,output_usd_per_million=300,cache_read_usd_per_million=12.5 WHERE model='gpt-image-2'`); err != nil {
		t.Fatal(err)
	}
	snapshots, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].OutputTokens != 1000000 {
		t.Fatal("image snapshot token totals lost", snapshots)
	}
	prices, err = a.priceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	amount, unpriced = recordCost(snapshots[0], prices)
	if unpriced || amount != 34.25 {
		t.Fatalf("snapshot changed after repricing: %v/%v", amount, unpriced)
	}
	var chargeAmount float64
	if err := a.db.QueryRow(`SELECT amount_usd FROM plan_charges WHERE plan_id=?`, imgPlan.ID).Scan(&chargeAmount); err != nil || math.Abs(chargeAmount-34.25) > 1e-6 {
		t.Fatalf("plan charge lost or altered: %v %v", chargeAmount, err)
	}
	if _, created, err := a.saveUsageMessage(ctx, raw); err != nil || created {
		t.Fatal("archived image replay reinserted", created, err)
	}
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, imgPlan.ID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if math.Abs(used-34.25) > 1e-6 {
		t.Fatal("archive or replay charged plan balance again", used)
	}
}
