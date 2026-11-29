package apptest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPlanIDValidationUniquenessAndImmutability(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	u1 := seedQuotaTestUser(t, a, "alice")
	orKey := seedTestOpenAICompatResource(t, a, "OpenRouter")
	enabled := true

	basePayload := func(planID, name string) planSavePayload {
		return planSavePayload{
			PlanID:               planID,
			Name:                 name,
			Enabled:              &enabled,
			ResourceKey:          orKey,
			ResourceSharePercent: 100,
			BudgetMode:           PlanBudgetFixed,
			WindowKey:            PlanWindowNone,
			BaselineUSD:          50,
			CycleMode:            PlanCycleFixedCycle,
			CycleDurationSeconds: 7 * 24 * 3600,
			AllocationMode:       PlanAllocationFixed,
			Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 10}},
		}
	}

	invalidIDs := []string{
		"",
		"   ",
		"-leading-dash",
		"_leading_underscore",
		"has space",
		"中文id",
		"bad.dot",
		"bad/slash",
		"bad@char",
		strings.Repeat("a", 81),
	}
	for _, bad := range invalidIDs {
		if _, err := a.createPlan(ctx, basePayload(bad, "Bad Plan")); err == nil {
			t.Fatalf("expected validation error for invalid plan_id %q", bad)
		}
	}

	// Valid IDs starting with letter or digit and using letters, digits, underscores, hyphens.
	p1, err := a.createPlan(ctx, basePayload("1st_Plan-Alpha_01", "Plan One"))
	if err != nil {
		t.Fatalf("createPlan valid digit-leading plan_id failed: %v", err)
	}
	if p1.PlanID != "1st_Plan-Alpha_01" {
		t.Fatalf("p1.PlanID = %q, want 1st_Plan-Alpha_01", p1.PlanID)
	}

	// Duplicate plan_id must be rejected with 409 Conflict.
	_, err = a.createPlan(ctx, basePayload("1st_Plan-Alpha_01", "Duplicate Plan"))
	if err == nil {
		t.Fatal("expected duplicate plan_id to fail")
	}
	if appErr, ok := err.(*AppError); !ok || appErr.Status != http.StatusConflict {
		t.Fatalf("expected 409 conflict error for duplicate plan_id, got: %T %v", err, err)
	}

	// Updating with empty or identical plan_id preserves original plan_id.
	updatedPayload := basePayload("", "Plan One Renamed")
	updated, err := a.Plans().UpdatePlan(ctx, p1.ID, updatedPayload)
	if err != nil {
		t.Fatalf("updatePlan preserving plan_id failed: %v", err)
	}
	if updated.PlanID != p1.PlanID || updated.Name != "Plan One Renamed" {
		t.Fatalf("updated plan = %+v, want plan_id=%q name=Plan One Renamed", updated, p1.PlanID)
	}

	// Attempting to mutate plan_id after creation must fail.
	if _, err := a.Plans().UpdatePlan(ctx, p1.ID, basePayload("different_id", "Plan One Renamed")); err == nil {
		t.Fatal("expected error when attempting to change plan_id on update")
	}
}

func TestUsageSnapshotsGroupedByPlanIDAndFilterable(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()

	u1 := seedQuotaTestUser(t, a, "alice")
	seedQuotaTestPrice(t, a, "codex", "gpt-5.4", 1.0)
	aliceKey := "sk-alice-snap-plan-key"
	seedQuotaTestAPIKey(t, a, u1, aliceKey)

	credA := seedTestCodexResource(t, a, "idx-snap-a", "codex-a.json", "a@example.com")
	credB := seedTestCodexResource(t, a, "idx-snap-b", "codex-b.json", "b@example.com")
	enabled := true

	_, err = a.createPlan(ctx, planSavePayload{
		PlanID:               "plan-alpha",
		Name:                 "Alpha Plan",
		Enabled:              &enabled,
		ResourceKey:          credA,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 50}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.createPlan(ctx, planSavePayload{
		PlanID:               "plan_beta-2",
		Name:                 "Beta Plan",
		Enabled:              &enabled,
		ResourceKey:          credB,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: u1, FixedBalanceUSD: 50}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Three requests on the exact same day/user/key/provider/model/endpoint:
	// 1) matches plan-alpha (idx-snap-a)
	// 2) matches plan_beta-2 (idx-snap-b)
	// 3) matches no plan (idx-unplanned)
	recA, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"codex","auth_index":"idx-snap-a","model":"gpt-5.4","endpoint":"/v1/responses","request_id":"req-snap-a1","timestamp":"2026-11-10T10:00:00+08:00","input_tokens":1000000,"total_tokens":1000000}`))
	if err != nil || !created || recA.PlanID != "plan-alpha" {
		t.Fatalf("recA: created=%v plan_id=%q err=%v", created, recA.PlanID, err)
	}
	recB, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"codex","auth_index":"idx-snap-b","model":"gpt-5.4","endpoint":"/v1/responses","request_id":"req-snap-b1","timestamp":"2026-11-10T11:00:00+08:00","input_tokens":2000000,"total_tokens":2000000}`))
	if err != nil || !created || recB.PlanID != "plan_beta-2" {
		t.Fatalf("recB: created=%v plan_id=%q err=%v", created, recB.PlanID, err)
	}
	recNone, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"codex","auth_index":"idx-unplanned","model":"gpt-5.4","endpoint":"/v1/responses","request_id":"req-snap-n1","timestamp":"2026-11-10T12:00:00+08:00","input_tokens":500000,"total_tokens":500000}`))
	if err != nil || !created || recNone.PlanID != "" {
		t.Fatalf("recNone: created=%v plan_id=%q err=%v", created, recNone.PlanID, err)
	}

	// Build daily snapshots for 2026-11-10.
	buildNow := snapshotTestTime("2026-11-11T02:00:00+08:00")
	if err := a.buildDailyUsageSnapshots(ctx, snapshotMidnight(buildNow), buildNow); err != nil {
		t.Fatal(err)
	}

	// Late arrival for plan-alpha must merge into the plan-alpha snapshot bucket, not empty plan_id.
	recALate, created, err := a.saveUsageMessage(ctx, []byte(`{"api_key":"`+aliceKey+`","provider":"codex","auth_index":"idx-snap-a","model":"gpt-5.4","endpoint":"/v1/responses","request_id":"req-snap-a2","timestamp":"2026-11-10T13:00:00+08:00","input_tokens":1000000,"total_tokens":1000000}`))
	if err != nil || !created || recALate.PlanID != "plan-alpha" {
		t.Fatalf("recALate: created=%v plan_id=%q err=%v", created, recALate.PlanID, err)
	}

	// Archive retained records (cutoff > 2026-11-10) so only usage_snapshots remains.
	archiveNow := snapshotTestTime("2026-11-25T02:00:00+08:00")
	if err := a.archiveUsage(ctx, archiveNow); err != nil {
		t.Fatal(err)
	}
	if got := snapshotCount(t, a, "usage_records"); got != 0 {
		t.Fatalf("expected all records archived, remaining=%d", got)
	}

	rows, err := a.db.Query(`SELECT plan_id, requests, total_tokens FROM usage_snapshots WHERE day = '2026-11-10' ORDER BY plan_id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	gotByPlan := map[string][2]int{}
	for rows.Next() {
		var pid string
		var reqs, tokens int
		if err := rows.Scan(&pid, &reqs, &tokens); err != nil {
			t.Fatal(err)
		}
		gotByPlan[pid] = [2]int{reqs, tokens}
	}
	if len(gotByPlan) != 3 {
		t.Fatalf("expected 3 snapshot rows grouped by plan_id, got %+v", gotByPlan)
	}
	if gotByPlan["plan-alpha"] != [2]int{2, 2000000} {
		t.Fatalf("plan-alpha snapshot = %+v, want [2, 2000000]", gotByPlan["plan-alpha"])
	}
	if gotByPlan["plan_beta-2"] != [2]int{1, 2000000} {
		t.Fatalf("plan_beta-2 snapshot = %+v, want [1, 2000000]", gotByPlan["plan_beta-2"])
	}
	if gotByPlan[""] != [2]int{1, 500000} {
		t.Fatalf("empty plan_id snapshot = %+v, want [1, 500000]", gotByPlan[""])
	}

	// Filter snapshots by plan_id via snapshotUsageRecords.
	alphaFilter := "plan-alpha"
	start := snapshotTestTime("2026-11-10T00:00:00+08:00")
	end := start.Add(24 * time.Hour)
	filtered, err := a.snapshotUsageRecords(ctx, UsageFilters{Start: &start, End: &end, PlanID: &alphaFilter})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].PlanID != "plan-alpha" || filtered[0].RecordCount != 2 {
		t.Fatalf("filtered snapshots = %+v, want 1 bucket with plan-alpha count=2", filtered)
	}
}
