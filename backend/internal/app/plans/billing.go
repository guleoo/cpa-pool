package plans

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/pool"
)

func (svc *Service) notifyUsageObservers(ctx context.Context, record core.UsageRecord) {
	svc.notifyUsageObserversWithPrices(ctx, record, nil)
}

func (svc *Service) notifyUsageObserversWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) {
	authIndex := ""
	if record.AuthIndex != nil {
		authIndex = strings.TrimSpace(*record.AuthIndex)
	}
	reqID := ""
	if record.RequestID != nil {
		reqID = strings.TrimSpace(*record.RequestID)
	}
	provider := ""
	if record.Provider != nil {
		provider = strings.ToLower(strings.TrimSpace(*record.Provider))
	}
	if svc.deps.RecordInspectionActivity != nil && authIndex != "" && svc.rt.Adapters().For(provider).Capabilities().Inspection {
		svc.deps.RecordInspectionActivity(authIndex, reqID)
	}
	if authIndex != "" {
		deltas := svc.computePoolWindowDeltas(ctx, record, cachedPrices)
		if len(deltas) > 0 {
			svc.applyPoolWindowDeltasTx(ctx, nil, deltas, core.DBTime(time.Now()))
		}
	}
}

// PlanRunner periodically reconciles plan cycles, dynamic window forecasts,
// and member balance conversions, then pushes router rule changes to CPA.

func (svc *Service) loadPlanMembersByPlan(ctx context.Context, planID int) ([]planMemberRecord, error) {
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT pm.id, pm.plan_id, pm.user_id, u.username, u.nickname, u.is_admin,
		       (u.disabled_at IS NOT NULL) AS disabled,
		       pm.share_percent, pm.fixed_balance_usd, pm.allocated_usd, pm.used_usd,
		       pm.cycle_key, pm.exhausted, CAST(pm.updated_at AS TEXT)
		FROM plan_members pm
		JOIN users u ON u.id = pm.user_id
		WHERE pm.plan_id = ?
		ORDER BY pm.user_id ASC
	`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []planMemberRecord{}
	for rows.Next() {
		var m planMemberRecord
		var updText string
		if err := rows.Scan(
			&m.ID, &m.PlanID, &m.UserID, &m.Username, &m.Nickname, &m.IsAdmin, &m.Disabled,
			&m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD,
			&m.CycleKey, &m.Exhausted, &updText,
		); err != nil {
			return nil, err
		}
		m.UpdatedAt = mustParseDBTime(updText)
		members = append(members, m)
	}
	return members, rows.Err()
}

func computePlanEffectivePool(plan planRecord, windowsByRes map[string]map[string]PoolResourceWindow) (windowUSD, poolUSD float64, basis string, remPercent *float64) {
	share := plan.ResourceSharePercent
	if share <= 0 {
		share = 100
	}
	if share > 100 {
		share = 100
	}
	if plan.BudgetMode == PlanBudgetFixed {
		b := core.MathRound(math.Max(0, plan.BaselineUSD), 4)
		return b, core.MathRound(b*(share/100.0), 4), "fixed_budget", nil
	}

	resWindows := windowsByRes[plan.ResourceKey]
	if plan.WindowKey == PlanWindowMonthly {
		if w, ok := resWindows[PlanWindowMonthly]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = budgetCapacityUSD(w)
				basis = core.NonBlank(w.ForecastBasis, "quota")
			}
		} else if w, ok := resWindows[PlanWindowWeekly]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = core.MathRound(budgetCapacityUSD(w)*(30.0/7.0), 4)
				basis = "weekly_extrapolated"
			}
		} else if w, ok := resWindows[PlanWindowDaily]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = core.MathRound(budgetCapacityUSD(w)*30.0, 4)
				basis = "daily_extrapolated"
			}
		}
	}
	var bound *PoolResourceWindow
	if plan.WindowKey != PlanWindowMonthly && plan.WindowKey != "" && plan.WindowKey != PlanWindowNone {
		if w, ok := resWindows[plan.WindowKey]; ok {
			bound = &w
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = budgetCapacityUSD(w)
				basis = core.NonBlank(w.ForecastBasis, "quota")
			}
		}
	} else if plan.WindowKey == PlanWindowMonthly {
		if w, ok := resWindows[PlanWindowMonthly]; ok {
			bound = &w
		}
	}

	if windowUSD <= 0 {
		windowUSD = core.MathRound(math.Max(0, plan.BaselineUSD), 4)
		basis = "baseline"
	}
	if bound != nil {
		if capped, by := capByOuterWindows(*bound, windowUSD, resWindows); by != "" {
			windowUSD = capped
			basis = "capped:" + by
		}
	}
	poolUSD = core.MathRound(windowUSD*(share/100.0), 4)
	return windowUSD, poolUSD, basis, remPercent
}

// capByOuterWindows limits the budget of a plan bound to window `bound` by the
// resource's other quota windows. A provider enforces every window at once, so a
// plan cannot spend more in `bound` than what it has already spent there plus
// what each outer window still allows. Only windows that constrain the whole
// bound window are considered:
//   - the outer window covers at least the bound window's models (it applies to
//     all models, or to the same model scope), and
//   - it does not reset before the bound window does, so its remaining quota
//     will not be refilled within the bound window's cycle.
//
// The remaining quota of an outer window is its forecast remaining USD (already
// net of the safety buffer), or zero when it is exhausted without a forecast.
// Windows with neither are skipped. It returns the capped budget and the key of
// the binding window, or by == "" when no outer window lowers the budget.
func capByOuterWindows(bound PoolResourceWindow, budget float64, resWindows map[string]PoolResourceWindow) (capped float64, by string) {
	capped = budget
	keys := make([]string, 0, len(resWindows))
	for k := range resWindows {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic choice of `by` on ties
	for _, k := range keys {
		w := resWindows[k]
		if k == bound.WindowKey || !windowScopeCovers(w.ModelScopeJSON, bound.ModelScopeJSON) || !windowOutlasts(w, bound) {
			continue
		}
		var remaining float64
		switch {
		case w.ForecastTotalUSD > 0:
			remaining = math.Max(0, w.ForecastRemainingUSD)
		case w.RemainingPercent <= 0:
			remaining = 0
		default:
			continue
		}
		limit := core.MathRound(math.Max(0, bound.CurrentCostUSD)+remaining, 4)
		if limit < capped {
			capped, by = limit, k
		}
	}
	return capped, by
}

// windowScopeCovers reports whether a window with scope `outer` applies to every
// request counted by a window with scope `inner`.
func windowScopeCovers(outer, inner string) bool {
	if windowScopeIsAll(outer) {
		return true
	}
	if windowScopeIsAll(inner) {
		return false
	}
	var a, b any
	if json.Unmarshal([]byte(outer), &a) != nil || json.Unmarshal([]byte(inner), &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

func windowScopeIsAll(scopeJSON string) bool {
	if strings.TrimSpace(scopeJSON) == "" {
		return true
	}
	var scope map[string]any
	if json.Unmarshal([]byte(scopeJSON), &scope) != nil || len(scope) == 0 {
		return true
	}
	kind, _ := scope["kind"].(string)
	return kind == "" || kind == "all"
}

// windowOutlasts reports whether window w resets no earlier than window bound,
// using the observed reset times when both are known and the window periods
// otherwise.
func windowOutlasts(w, bound PoolResourceWindow) bool {
	if w.ResetAtMS > 0 && bound.ResetAtMS > 0 {
		return w.ResetAtMS+60_000 >= bound.ResetAtMS
	}
	wp, bp := windowPeriodSeconds(w), windowPeriodSeconds(bound)
	return wp > 0 && bp > 0 && wp > bp
}

func windowPeriodSeconds(w PoolResourceWindow) int64 {
	if w.PeriodSeconds > 0 {
		return w.PeriodSeconds
	}
	switch strings.ToLower(strings.TrimSpace(w.WindowKey)) {
	case PlanWindow5h:
		return planFiveHourPeriodSeconds
	case PlanWindowDaily:
		return planDailyPeriodSeconds
	case PlanWindowWeekly:
		return planWeeklyPeriodSeconds
	case PlanWindowMonthly:
		return planMonthlyApproxPeriodSeconds
	}
	return 0
}

// budgetCapacityUSD is the estimated window capacity minus the safety buffer
// that is never handed out to plan members.
func budgetCapacityUSD(w PoolResourceWindow) float64 {
	return core.MathRound(w.ForecastTotalUSD*(1-pool.ForecastBufferFraction), 4)
}

func defaultPeriodSecondsForWindow(windowKey string) int64 {
	switch strings.ToLower(strings.TrimSpace(windowKey)) {
	case PlanWindow5h:
		return planFiveHourPeriodSeconds
	case PlanWindowDaily:
		return planDailyPeriodSeconds
	case PlanWindowWeekly:
		return planWeeklyPeriodSeconds
	case PlanWindowMonthly:
		return planMonthlyApproxPeriodSeconds
	default:
		return planWeeklyPeriodSeconds
	}
}

func resolvePlanCycle(plan planRecord, windowsByRes map[string]map[string]PoolResourceWindow, now time.Time) (cycleKey string, startAt, endAt time.Time, active bool) {
	now = now.In(core.TimeLocation)
	switch plan.CycleMode {
	case PlanCycleNeverExpires:
		return PlanCycleNeverExpires, plan.CreatedAt.In(core.TimeLocation), time.Time{}, true

	case PlanCycleOneTime:
		if plan.StartsAt != nil {
			startAt = plan.StartsAt.In(core.TimeLocation)
		} else {
			startAt = plan.CreatedAt.In(core.TimeLocation)
		}
		if plan.EndsAt != nil {
			endAt = plan.EndsAt.In(core.TimeLocation)
		} else {
			endAt = startAt
		}
		cycleKey = fmt.Sprintf("one_time:%d:%d", startAt.Unix(), endAt.Unix())
		active = !now.Before(startAt) && now.Before(endAt)
		return cycleKey, startAt, endAt, active

	case PlanCycleFollowResource:
		if plan.WindowKey != "" && plan.WindowKey != PlanWindowNone && plan.WindowKey != PlanWindowMonthly {
			if w, ok := windowsByRes[plan.ResourceKey][plan.WindowKey]; ok && w.ResetAtMS > 0 {
				obsEnd := time.UnixMilli(w.ResetAtMS).In(core.TimeLocation)
				periodSec := w.PeriodSeconds
				if periodSec <= 0 {
					periodSec = defaultPeriodSecondsForWindow(plan.WindowKey)
				}
				obsStart := obsEnd.Add(-time.Duration(periodSec) * time.Second)
				if w.CycleStartMS > 0 {
					obsStart = time.UnixMilli(w.CycleStartMS).In(core.TimeLocation)
				}
				prefix := "res:" + plan.WindowKey + ":"
				if strings.HasPrefix(plan.CurrentCycleKey, prefix) && plan.CurrentCycleEndAt != nil {
					diff := obsEnd.Unix() - plan.CurrentCycleEndAt.Unix()
					if diff < 0 {
						diff = -diff
					}
					if diff <= planCycleJitterToleranceSec {
						curStart := obsStart
						if plan.CurrentCycleStartAt != nil {
							curStart = plan.CurrentCycleStartAt.In(core.TimeLocation)
						}
						return plan.CurrentCycleKey, curStart, *plan.CurrentCycleEndAt, true
					}
				}
				cycleKey = fmt.Sprintf("res:%s:%d", plan.WindowKey, obsEnd.Unix())
				return cycleKey, obsStart, obsEnd, true
			}
		}
		// Fallback before first resource window observation: step fixed window duration.
		anchor := plan.CreatedAt.In(core.TimeLocation)
		if plan.StartsAt != nil {
			anchor = plan.StartsAt.In(core.TimeLocation)
		}
		durSec := plan.CycleDurationSeconds
		if durSec <= 0 {
			durSec = defaultPeriodSecondsForWindow(plan.WindowKey)
		}
		startAt, endAt = stepFixedCycle(anchor, now, durSec, false)
		cycleKey = fmt.Sprintf("res_fallback:%s:%d", plan.WindowKey, startAt.Unix())
		return cycleKey, startAt, endAt, true

	default: // PlanCycleFixedCycle
		anchor := plan.CreatedAt.In(core.TimeLocation)
		if plan.StartsAt != nil {
			anchor = plan.StartsAt.In(core.TimeLocation)
		}
		isMonthly := plan.WindowKey == PlanWindowMonthly && plan.CycleDurationSeconds == 0
		if plan.StartsAt != nil && now.Before(anchor) {
			endAt = advanceCycleEnd(anchor, plan.CycleDurationSeconds, isMonthly)
			cycleKey = fmt.Sprintf("fixed:%d", anchor.Unix())
			return cycleKey, anchor, endAt, false
		}
		if plan.EndsAt != nil && !now.Before(plan.EndsAt.In(core.TimeLocation)) {
			startAt, endAt = stepFixedCycle(anchor, plan.EndsAt.In(core.TimeLocation).Add(-time.Second), plan.CycleDurationSeconds, isMonthly)
			cycleKey = fmt.Sprintf("fixed:%d", startAt.Unix())
			return cycleKey, startAt, endAt, false
		}
		startAt, endAt = stepFixedCycle(anchor, now, plan.CycleDurationSeconds, isMonthly)
		cycleKey = fmt.Sprintf("fixed:%d", startAt.Unix())
		return cycleKey, startAt, endAt, true
	}
}

func cycleEndPointer(end time.Time) *time.Time {
	if end.IsZero() {
		return nil
	}
	return &end
}

func advanceCycleEnd(start time.Time, durSec int64, isMonthly bool) time.Time {
	if isMonthly {
		return start.AddDate(0, 1, 0)
	}
	if durSec <= 0 {
		durSec = planWeeklyPeriodSeconds
	}
	return start.Add(time.Duration(durSec) * time.Second)
}

func stepFixedCycle(anchor, target time.Time, durSec int64, isMonthly bool) (time.Time, time.Time) {
	if isMonthly {
		cur := anchor
		if target.Before(cur) {
			return cur, cur.AddDate(0, 1, 0)
		}
		for i := 0; i < 2400; i++ {
			next := cur.AddDate(0, 1, 0)
			if target.Before(next) {
				return cur, next
			}
			cur = next
		}
		return cur, cur.AddDate(0, 1, 0)
	}
	if durSec <= 0 {
		durSec = planWeeklyPeriodSeconds
	}
	dur := time.Duration(durSec) * time.Second
	if target.Before(anchor) {
		return anchor, anchor.Add(dur)
	}
	steps := int64(target.Sub(anchor) / dur)
	start := anchor.Add(time.Duration(steps) * dur)
	return start, start.Add(dur)
}

const planSelectColumns = `
	id, plan_id, name, description, enabled,
	resource_key, resource_kind, resource_provider, resource_label, resource_share_percent,
	budget_mode, window_key, baseline_usd, cycle_mode, cycle_duration_seconds,
	CAST(starts_at AS TEXT), CAST(ends_at AS TEXT),
	current_cycle_key, CAST(current_cycle_start_at AS TEXT), CAST(current_cycle_end_at AS TEXT),
	allocation_mode, recalc_interval_minutes, tolerance_usd, priority, allowed_models_json,
	CAST(last_recalc_at AS TEXT), CAST(created_at AS TEXT), CAST(updated_at AS TEXT)
`

func scanPlanRecord(scanner interface{ Scan(...any) error }) (planRecord, error) {
	var p planRecord
	var startsAt, endsAt, curStart, curEnd, lastRecalc sql.NullString
	var createdAt, updatedAt string
	if err := scanner.Scan(
		&p.ID, &p.PlanID, &p.Name, &p.Description, &p.Enabled,
		&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
		&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
		&startsAt, &endsAt,
		&p.CurrentCycleKey, &curStart, &curEnd,
		&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD, &p.Priority, &p.AllowedModels,
		&lastRecalc, &createdAt, &updatedAt,
	); err != nil {
		return planRecord{}, err
	}
	p.StartsAt = core.TimePtr(startsAt)
	p.EndsAt = core.TimePtr(endsAt)
	p.CurrentCycleStartAt = core.TimePtr(curStart)
	p.CurrentCycleEndAt = core.TimePtr(curEnd)
	p.LastRecalcAt = core.TimePtr(lastRecalc)
	p.CreatedAt = mustParseDBTime(createdAt)
	p.UpdatedAt = mustParseDBTime(updatedAt)
	return p, nil
}

func (svc *Service) loadAllPlanRecords(ctx context.Context) ([]planRecord, map[int][]planMemberRecord, error) {
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `SELECT `+planSelectColumns+` FROM plans ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	plans := []planRecord{}
	for rows.Next() {
		p, err := scanPlanRecord(rows)
		if err != nil {
			return nil, nil, err
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	mRows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT pm.id, pm.plan_id, pm.user_id, u.username, u.nickname, u.is_admin,
		       (u.disabled_at IS NOT NULL) AS disabled,
		       pm.share_percent, pm.fixed_balance_usd, pm.allocated_usd, pm.used_usd,
		       pm.cycle_key, pm.exhausted, CAST(pm.updated_at AS TEXT)
		FROM plan_members pm
		JOIN users u ON u.id = pm.user_id
		ORDER BY pm.plan_id ASC, pm.user_id ASC
	`)
	if err != nil {
		return nil, nil, err
	}
	defer mRows.Close()
	membersByPlan := map[int][]planMemberRecord{}
	for mRows.Next() {
		var m planMemberRecord
		var updText string
		if err := mRows.Scan(
			&m.ID, &m.PlanID, &m.UserID, &m.Username, &m.Nickname, &m.IsAdmin, &m.Disabled,
			&m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD,
			&m.CycleKey, &m.Exhausted, &updText,
		); err != nil {
			return nil, nil, err
		}
		m.UpdatedAt = mustParseDBTime(updText)
		membersByPlan[m.PlanID] = append(membersByPlan[m.PlanID], m)
	}
	return plans, membersByPlan, mRows.Err()
}

func (svc *Service) reconcileAllPlans(ctx context.Context, forceNoTolerance bool, reason string) (int, error) {
	svc.refreshResourceWindowsIfNeeded(ctx)

	svc.rt.UsageMu.Lock()
	changed, routerDirty, err := svc.reconcileAllPlansLocked(ctx, forceNoTolerance, reason)
	svc.rt.UsageMu.Unlock()
	if err != nil {
		return 0, err
	}
	if routerDirty {
		svc.bumpRouterRulesAndPushAsync(ctx)
	}
	return changed, nil
}

func (svc *Service) refreshResourceWindowsIfNeeded(ctx context.Context) {
	if svc.rt.PoolGW == nil {
		cfg, err := svc.rt.LoadConfig(ctx)
		if err != nil || strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
			return
		}
	}
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT DISTINCT resource_key
		FROM plans
		WHERE enabled = 1 AND budget_mode = 'window_forecast' AND resource_key <> ''
	`)
	if err != nil {
		return
	}
	neededKeys := map[string]struct{}{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err == nil && strings.TrimSpace(key) != "" {
			neededKeys[strings.TrimSpace(key)] = struct{}{}
		}
	}
	rows.Close()
	if len(neededKeys) == 0 {
		return
	}
	var latestObs sql.NullString
	_ = svc.rt.ReadConn().QueryRowContext(ctx, `SELECT MAX(CAST(observed_at AS TEXT)) FROM pool_resource_windows`).Scan(&latestObs)
	if latestObs.Valid {
		if t, ok := core.ParseDBTime(latestObs.String); ok && time.Since(t) < 2*time.Minute {
			return
		}
	}
	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return
	}
	for key := range neededKeys {
		res, ok := resByKey[key]
		if !ok || res.Kind != pool.KindCredential || res.Status == pool.StatusDisabled || res.Status == pool.StatusMissing {
			continue
		}
		if obsWindows, obsErr := svc.rt.Adapters().ObserveWindows(ctx, svc.rt.Gateway(), res); obsErr == nil && len(obsWindows) > 0 {
			_ = svc.observePoolResourceWindows(ctx, res, obsWindows, nil, nil, time.Now())
		}
	}
}

func (svc *Service) reconcileAllPlansLocked(ctx context.Context, forceNoTolerance bool, reason string) (int, bool, error) {
	plans, membersByPlan, err := svc.loadAllPlanRecords(ctx)
	if err != nil {
		return 0, false, err
	}
	if len(plans) == 0 {
		return 0, false, nil
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return 0, false, err
	}
	now := time.Now()
	totalChanged := 0
	anyRouterDirty := false
	for _, plan := range plans {
		changed, dirty, err := svc.reconcileSinglePlanLocked(ctx, plan, membersByPlan[plan.ID], windowsByRes, now, forceNoTolerance, reason)
		if err != nil {
			return totalChanged, anyRouterDirty, err
		}
		totalChanged += changed
		if dirty {
			anyRouterDirty = true
		}
	}
	return totalChanged, anyRouterDirty, nil
}

func (svc *Service) reconcileSinglePlanLocked(
	ctx context.Context,
	plan planRecord,
	members []planMemberRecord,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
	forceNoTolerance bool,
	reason string,
) (int, bool, error) {
	nowStr := core.DBTime(now)
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(plan, windowsByRes, now)
	rolledOver := plan.CurrentCycleKey != "" && plan.CurrentCycleKey != cycleKey
	bootstrapped := plan.CurrentCycleKey == ""
	_, poolUSD, _, _ := computePlanEffectivePool(plan, windowsByRes)

	endChanged := (plan.CurrentCycleEndAt == nil && !cycleEnd.IsZero()) ||
		(plan.CurrentCycleEndAt != nil && !plan.CurrentCycleEndAt.Equal(cycleEnd))
	needPlanCycleUpdate := rolledOver || bootstrapped || plan.CurrentCycleStartAt == nil || endChanged
	type memberUpdate struct {
		m             planMemberRecord
		used          float64
		target        float64
		nextAllocated float64
		nextExhausted bool
	}
	pendingUpdates := make([]memberUpdate, 0, len(members))
	for _, m := range members {
		used := m.UsedUSD
		if rolledOver || (m.CycleKey != "" && m.CycleKey != cycleKey) {
			used = 0
		}
		var target float64
		if plan.AllocationMode == PlanAllocationFixed {
			target = core.MathRound(math.Max(0, m.FixedBalanceUSD), 2)
		} else {
			target = core.MathRound(math.Max(0, poolUSD*(m.SharePercent/100.0)), 2)
		}
		nextAllocated := target
		if plan.AllocationMode == PlanAllocationPercent && !forceNoTolerance && !rolledOver && !bootstrapped && m.CycleKey == cycleKey && m.AllocatedUSD > 0 {
			if math.Abs(target-m.AllocatedUSD) < plan.ToleranceUSD {
				nextAllocated = m.AllocatedUSD
			}
		}
		nextExhausted := nextAllocated <= 0 || used >= nextAllocated
		if rolledOver || m.CycleKey != cycleKey || math.Abs(nextAllocated-m.AllocatedUSD) > 1e-6 || math.Abs(used-m.UsedUSD) > 1e-6 || nextExhausted != m.Exhausted {
			pendingUpdates = append(pendingUpdates, memberUpdate{
				m:             m,
				used:          used,
				target:        target,
				nextAllocated: nextAllocated,
				nextExhausted: nextExhausted,
			})
		}
	}

	if !needPlanCycleUpdate && len(pendingUpdates) == 0 && !forceNoTolerance && plan.LastRecalcAt != nil {
		interval := time.Duration(max(plan.RecalcIntervalMinutes, 1)) * time.Minute
		if now.Sub(*plan.LastRecalcAt) < interval {
			return 0, false, nil
		}
	}

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	changed := 0
	routerDirty := false

	if needPlanCycleUpdate {
		if _, err := tx.ExecContext(ctx, `
			UPDATE plans
			SET current_cycle_key = ?, current_cycle_start_at = ?, current_cycle_end_at = ?, last_recalc_at = ?, updated_at = ?
			WHERE id = ?
		`, cycleKey, core.DBTime(cycleStart), core.DBTimePtr(cycleEndPointer(cycleEnd)), nowStr, nowStr, plan.ID); err != nil {
			return 0, false, err
		}
		if rolledOver {
			routerDirty = true
			svc.insertPlanLogTx(ctx, tx, plan.ID, plan.Name, 0, "", "cycle_rollover", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("计划进入新周期 (%s)", cycleKey), nowStr)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE plans SET last_recalc_at = ? WHERE id = ?`, nowStr, plan.ID); err != nil {
			return 0, false, err
		}
	}

	for _, u := range pendingUpdates {
		m := u.m
		if _, err := tx.ExecContext(ctx, `
			UPDATE plan_members
			SET allocated_usd = ?, used_usd = ?, cycle_key = ?, exhausted = ?, updated_at = ?
			WHERE id = ?
		`, u.nextAllocated, core.MathRound(u.used, 8), cycleKey, u.nextExhausted, nowStr, m.ID); err != nil {
			return 0, false, err
		}
		changed++
		if u.nextExhausted != m.Exhausted || rolledOver {
			routerDirty = true
		}
		if math.Abs(u.nextAllocated-m.AllocatedUSD) > 1e-6 || rolledOver {
			prev := m.AllocatedUSD
			tgt := u.target
			next := u.nextAllocated
			delta := core.MathRound(u.nextAllocated-m.AllocatedUSD, 4)
			action := "recalc"
			if rolledOver {
				action = "cycle_reset"
			}
			svc.insertPlanLogTx(ctx, tx, plan.ID, plan.Name, m.UserID, m.Username, action, &prev, &tgt, &next, delta, m.SharePercent, u.used, poolUSD, cycleKey, reason, nowStr)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	committed = true
	if changed > 0 || rolledOver {
		svc.invalidateRouterSnapshotCache()
	}
	return changed, routerDirty, nil
}

func (svc *Service) insertPlanLogTx(
	ctx context.Context,
	tx *sql.Tx,
	planID int,
	planName string,
	userID int,
	username string,
	action string,
	prevBal, targetBal, newBal *float64,
	delta, sharePercent, consumedUSD, planPoolUSD float64,
	cycleKey, reason, nowStr string,
) {
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO plan_logs (
			plan_id, plan_name, user_id, username, action,
			previous_balance_usd, target_balance_usd, new_balance_usd, delta_usd,
			share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, planID, planName, userID, username, action,
		core.QuotaAmountArg(prevBal), core.QuotaAmountArg(targetBal), core.QuotaAmountArg(newBal), core.MathRound(delta, 4),
		core.MathRound(sharePercent, 4), core.MathRound(consumedUSD, 6), core.MathRound(planPoolUSD, 4), cycleKey, reason, nowStr,
	)
	_, _ = tx.ExecContext(ctx, `
		DELETE FROM plan_logs
		WHERE id < COALESCE((SELECT id FROM plan_logs ORDER BY id DESC LIMIT 1 OFFSET ?), 0)
	`, planMaxLogs-1)
}

func planAllowsUsageTimestamp(plan planRecord, ts time.Time) bool {
	if plan.CycleMode == PlanCycleOneTime || plan.CycleMode == PlanCycleFixedCycle {
		if plan.StartsAt != nil && ts.Before(*plan.StartsAt) {
			return false
		}
		if plan.EndsAt != nil && !ts.Before(*plan.EndsAt) {
			return false
		}
	}
	return true
}

func (svc *Service) applyPlanChargeWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return svc.applyPlanChargeInternal(ctx, record, cachedPrices, false, false)
}

// settleUsageAfterInsertWithPrices runs plan charging, quota_settled=1 marking, and
// pool_resource_windows incremental updates inside a single SQLite write transaction.
func (svc *Service) settleUsageAfterInsertWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return svc.applyPlanChargeInternal(ctx, record, cachedPrices, true, true)
}

func (svc *Service) applyPlanChargeInternal(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice, markSettled, updateWindows bool) error {
	provider := ""
	if record.Provider != nil {
		provider = strings.ToLower(strings.TrimSpace(*record.Provider))
	}
	authIndex := ""
	if record.AuthIndex != nil {
		authIndex = strings.TrimSpace(*record.AuthIndex)
	}
	authName := ""
	if record.Auth != nil {
		authName = strings.TrimSpace(*record.Auth)
	}
	model := ""
	if record.Model != nil {
		model = strings.TrimSpace(*record.Model)
	}
	usageIdent := pool.UsageIdentity{
		Provider:  provider,
		AuthIndex: authIndex,
		AuthName:  authName,
		Model:     model,
	}

	if updateWindows && svc.deps.RecordInspectionActivity != nil && authIndex != "" && svc.rt.Adapters().For(provider).Capabilities().Inspection {
		reqID := ""
		if record.RequestID != nil {
			reqID = strings.TrimSpace(*record.RequestID)
		}
		svc.deps.RecordInspectionActivity(authIndex, reqID)
	}

	commitNoPlanMatch := func() error {
		var deltas []poolWindowDelta
		if updateWindows && authIndex != "" {
			deltas = svc.computePoolWindowDeltas(ctx, record, cachedPrices)
		}
		if len(deltas) == 0 {
			if markSettled {
				_, err := svc.rt.DB.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID)
				return err
			}
			return nil
		}
		tx, err := svc.rt.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if markSettled {
			if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID); err != nil {
				return err
			}
		}
		svc.applyPoolWindowDeltasTx(ctx, tx, deltas, core.DBTime(time.Now()))
		return tx.Commit()
	}

	userID, username, ok, err := svc.resolveUsageRecordUser(ctx, record)
	if err != nil {
		return err
	}
	if !ok {
		return commitNoPlanMatch()
	}

	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT p.id, p.plan_id, p.name, p.description, p.enabled,
		       p.resource_key, p.resource_kind, p.resource_provider, p.resource_label, p.resource_share_percent,
		       p.budget_mode, p.window_key, p.baseline_usd, p.cycle_mode, p.cycle_duration_seconds,
		       CAST(p.starts_at AS TEXT), CAST(p.ends_at AS TEXT),
		       p.current_cycle_key, CAST(p.current_cycle_start_at AS TEXT), CAST(p.current_cycle_end_at AS TEXT),
		       p.allocation_mode, p.recalc_interval_minutes, p.tolerance_usd, p.priority, p.allowed_models_json,
		       CAST(p.last_recalc_at AS TEXT), CAST(p.created_at AS TEXT), CAST(p.updated_at AS TEXT),
		       pm.id, pm.share_percent, pm.fixed_balance_usd, pm.allocated_usd, pm.used_usd, pm.cycle_key, pm.exhausted
		FROM plan_members pm
		JOIN plans p ON p.id = pm.plan_id
		WHERE pm.user_id = ? AND p.enabled = 1
	`, userID)
	if err != nil {
		return err
	}
	type candidateMatch struct {
		plan               planRecord
		member             planMemberRecord
		cycleKey           string
		cycleStart         time.Time
		cycleEnd           time.Time
		active             bool
		effectiveExhausted bool
	}
	var rawCandidates []candidateMatch
	for rows.Next() {
		var p planRecord
		var m planMemberRecord
		var startsAt, endsAt, curStart, curEnd, lastRecalc sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(
			&p.ID, &p.PlanID, &p.Name, &p.Description, &p.Enabled,
			&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
			&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
			&startsAt, &endsAt,
			&p.CurrentCycleKey, &curStart, &curEnd,
			&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD, &p.Priority, &p.AllowedModels,
			&lastRecalc, &createdAt, &updatedAt,
			&m.ID, &m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD, &m.CycleKey, &m.Exhausted,
		); err != nil {
			rows.Close()
			return err
		}
		p.StartsAt = core.TimePtr(startsAt)
		p.EndsAt = core.TimePtr(endsAt)
		p.CurrentCycleStartAt = core.TimePtr(curStart)
		p.CurrentCycleEndAt = core.TimePtr(curEnd)
		p.LastRecalcAt = core.TimePtr(lastRecalc)
		p.CreatedAt = mustParseDBTime(createdAt)
		p.UpdatedAt = mustParseDBTime(updatedAt)
		m.PlanID = p.ID
		m.UserID = userID
		m.Username = username
		rawCandidates = append(rawCandidates, candidateMatch{plan: p, member: m})
	}
	rows.Close()
	if len(rawCandidates) == 0 {
		return commitNoPlanMatch()
	}

	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return err
	}
	var candidates []candidateMatch
	var neededResKeys []string
	for _, c := range rawCandidates {
		res, ok := resByKey[c.plan.ResourceKey]
		if !ok {
			res = fallbackPoolResourceForPlan(c.plan)
		}
		if !svc.rt.Adapters().MatchUsage(res, usageIdent) {
			continue
		}
		if !planAllowsUsageTimestamp(c.plan, record.Timestamp) {
			continue
		}
		if record.Model != nil && !c.plan.AllowedModels.Allows(*record.Model) {
			continue
		}
		candidates = append(candidates, c)
		if c.plan.ResourceKey != "" {
			neededResKeys = append(neededResKeys, c.plan.ResourceKey)
		}
	}
	if len(candidates) == 0 {
		return commitNoPlanMatch()
	}

	now := time.Now()
	windowsByRes, _ := svc.loadPoolResourceWindowsForKeys(ctx, neededResKeys)

	activeCandidates := make([]candidateMatch, 0, len(candidates))
	for i := range candidates {
		c := candidates[i]
		c.cycleKey, c.cycleStart, c.cycleEnd, c.active = resolvePlanCycle(c.plan, windowsByRes, now)
		if !c.active {
			continue
		}
		if c.member.CycleKey != "" && c.member.CycleKey != c.cycleKey {
			c.effectiveExhausted = false
		} else {
			c.effectiveExhausted = c.member.Exhausted
		}
		activeCandidates = append(activeCandidates, c)
	}
	if len(activeCandidates) == 0 {
		return commitNoPlanMatch()
	}
	sort.SliceStable(activeCandidates, func(i, j int) bool {
		a, b := activeCandidates[i], activeCandidates[j]
		return planChargeBefore(
			planChargeKey{a.effectiveExhausted, a.plan.Priority, len(a.plan.AllowedModels) > 0, a.cycleEnd, a.plan.ID},
			planChargeKey{b.effectiveExhausted, b.plan.Priority, len(b.plan.AllowedModels) > 0, b.cycleEnd, b.plan.ID},
		)
	})
	matched := &activeCandidates[0]
	cycleKey := matched.cycleKey
	cycleStart := matched.cycleStart
	cycleEnd := matched.cycleEnd

	if matched.plan.CurrentCycleKey != cycleKey || matched.member.CycleKey != cycleKey {
		planMembers, err := svc.loadPlanMembersByPlan(ctx, matched.plan.ID)
		if err == nil {
			_, _, _ = svc.reconcileSinglePlanLocked(ctx, matched.plan, planMembers, windowsByRes, now, true, "记账前周期切换")
			_ = svc.rt.DB.QueryRowContext(ctx, `SELECT allocated_usd, used_usd, cycle_key, exhausted FROM plan_members WHERE id = ?`, matched.member.ID).Scan(&matched.member.AllocatedUSD, &matched.member.UsedUSD, &matched.member.CycleKey, &matched.member.Exhausted)
		}
	} else if matched.plan.CurrentCycleStartAt == nil || (matched.plan.CurrentCycleEndAt == nil && !cycleEnd.IsZero()) {
		_, _ = svc.rt.DB.ExecContext(ctx, `UPDATE plans SET current_cycle_key = ?, current_cycle_start_at = ?, current_cycle_end_at = ? WHERE id = ?`, cycleKey, core.DBTime(cycleStart), core.DBTimePtr(cycleEndPointer(cycleEnd)), matched.plan.ID)
	}

	var existing int
	err = svc.rt.ReadConn().QueryRowContext(ctx, `SELECT id FROM plan_charges WHERE dedupe_key = ? AND plan_member_id = ?`, record.DedupeKey, matched.member.ID).Scan(&existing)
	if err == nil {
		if matched.plan.PlanID != "" {
			_, _ = svc.rt.DB.ExecContext(ctx, `UPDATE usage_records SET plan_id = ? WHERE id = ? AND plan_id = ''`, matched.plan.PlanID, record.ID)
		}
		return commitNoPlanMatch()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	prices, err := svc.deps.Usage.LoadPriceMapOnce(ctx, cachedPrices)
	if err != nil {
		return err
	}
	amount, unpriced := pricing.RecordCost(record, prices)
	amount = core.MathRound(amount, 8)
	nextUsed := matched.member.UsedUSD
	if !unpriced && amount > 0 {
		nextUsed = core.MathRound(nextUsed+amount, 8)
	}
	wasExhausted := matched.member.Exhausted
	nextExhausted := matched.member.AllocatedUSD <= 0 || nextUsed >= matched.member.AllocatedUSD
	nowStr := core.DBTime(now)

	var windowDeltas []poolWindowDelta
	if updateWindows && authIndex != "" {
		windowDeltas = svc.computePoolWindowDeltas(ctx, record, cachedPrices)
	}

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plan_charges (usage_record_id, dedupe_key, plan_id, plan_member_id, user_id, cycle_key, amount_usd, unpriced, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, record.ID, record.DedupeKey, matched.plan.ID, matched.member.ID, userID, cycleKey, amount, unpriced, nowStr); err != nil {
		if core.IsUniqueConstraintError(err) {
			return nil
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE plan_members
		SET used_usd = ?, cycle_key = ?, exhausted = ?, updated_at = ?
		WHERE id = ?
	`, nextUsed, cycleKey, nextExhausted, nowStr, matched.member.ID); err != nil {
		return err
	}
	if !wasExhausted && nextExhausted {
		_, poolUSD, _, _ := computePlanEffectivePool(matched.plan, windowsByRes)
		alloc := matched.member.AllocatedUSD
		svc.insertPlanLogTx(ctx, tx, matched.plan.ID, matched.plan.Name, userID, username, "exhausted", &alloc, &alloc, &alloc, 0, matched.member.SharePercent, nextUsed, poolUSD, cycleKey, "计划当前周期余额已耗尽，自动暂停该计划路由权限", nowStr)
	}
	if markSettled {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET plan_id = ?, quota_settled = 1 WHERE id = ?`, matched.plan.PlanID, record.ID); err != nil {
			return err
		}
	} else if matched.plan.PlanID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET plan_id = ? WHERE id = ?`, matched.plan.PlanID, record.ID); err != nil {
			return err
		}
	}
	if len(windowDeltas) > 0 {
		svc.applyPoolWindowDeltasTx(ctx, tx, windowDeltas, nowStr)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true

	if !wasExhausted && nextExhausted {
		svc.bumpRouterRulesAndPushAsync(ctx)
	}
	return nil
}

func fallbackPoolResourceForPlan(p planRecord) pool.PoolResource {
	res := pool.PoolResource{
		ResourceKey: p.ResourceKey,
		Kind:        p.ResourceKind,
		Provider:    p.ResourceProvider,
		DisplayName: p.ResourceLabel,
		Status:      pool.StatusMissing,
	}
	if strings.HasPrefix(p.ResourceKey, "cred:") {
		parts := strings.SplitN(p.ResourceKey, ":", 3)
		if len(parts) == 3 {
			res.RouteProvider = parts[1]
			res.RouteAuthIndex = parts[2]
		}
	} else if strings.HasPrefix(p.ResourceKey, "provider:") {
		rest := strings.TrimPrefix(p.ResourceKey, "provider:")
		res.RouteProvider = rest
		if strings.HasPrefix(rest, "openai-compatible-") {
			res.RouteCompatName = strings.TrimPrefix(rest, "openai-compatible-")
		}
	}
	return res
}

func (svc *Service) resolveUsageRecordUser(ctx context.Context, record core.UsageRecord) (int, string, bool, error) {
	if record.UsageUsername != nil && strings.TrimSpace(*record.UsageUsername) != "" {
		user, err := svc.deps.Users.UserByUsername(ctx, *record.UsageUsername)
		if err == nil {
			return user.ID, user.Username, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, "", false, err
		}
	}
	if strings.TrimSpace(record.KeyHash) != "" {
		var userID int
		var username string
		err := svc.rt.ReadConn().QueryRowContext(ctx, `
			SELECT u.id, u.username
			FROM user_api_keys k
			JOIN users u ON u.id = k.user_id
			WHERE k.api_key_hash = ?
		`, strings.TrimSpace(record.KeyHash)).Scan(&userID, &username)
		if err == nil {
			return userID, username, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, "", false, err
		}
	}
	return 0, "", false, nil
}
