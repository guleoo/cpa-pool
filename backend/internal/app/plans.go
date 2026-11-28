package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"cpa-pool/backend/internal/pool"
)

const (
	PlanBudgetWindowForecast = "window_forecast"
	PlanBudgetFixed          = "fixed"

	PlanWindowNone    = pool.WindowNone
	PlanWindow5h      = pool.Window5h
	PlanWindowDaily   = pool.WindowDaily
	PlanWindowWeekly  = pool.WindowWeekly
	PlanWindowMonthly = pool.WindowMonthly

	PlanCycleOneTime        = "one_time"
	PlanCycleFixedCycle     = "fixed_cycle"
	PlanCycleFollowResource = "follow_resource"

	PlanAllocationPercent = "percent"
	PlanAllocationFixed   = "fixed"

	planMaxLogs                    = 500
	planCycleJitterToleranceSec    = 30
	planFiveHourPeriodSeconds      = pool.FiveHourPeriodSeconds
	planDailyPeriodSeconds         = pool.DailyPeriodSeconds
	planWeeklyPeriodSeconds        = pool.WeeklyPeriodSeconds
	planMonthlyApproxPeriodSeconds = pool.MonthlyApproxSeconds
)

type PlanMemberRow struct {
	ID              int     `json:"id"`
	PlanID          int     `json:"plan_id"`
	UserID          int     `json:"user_id"`
	Username        string  `json:"username"`
	Nickname        string  `json:"nickname"`
	IsAdmin         bool    `json:"is_admin"`
	Disabled        bool    `json:"disabled"`
	SharePercent    float64 `json:"share_percent"`
	FixedBalanceUSD float64 `json:"fixed_balance_usd"`
	AllocatedUSD    float64 `json:"allocated_usd"`
	UsedUSD         float64 `json:"used_usd"`
	RemainingUSD    float64 `json:"remaining_usd"`
	ConsumedPercent float64 `json:"consumed_percent"`
	CycleKey        string  `json:"cycle_key"`
	Exhausted       bool    `json:"exhausted"`
	UpdatedAt       string  `json:"updated_at"`
}

type PlanRow struct {
	ID                     int             `json:"id"`
	Name                   string          `json:"name"`
	Description            string          `json:"description"`
	Enabled                bool            `json:"enabled"`
	ActiveNow              bool            `json:"active_now"`
	ResourceKey            string          `json:"resource_key"`
	ResourceKind           string          `json:"resource_kind"`
	ResourceProvider       string          `json:"resource_provider"`
	ResourceLabel          string          `json:"resource_label"`
	ResourceStatus         string          `json:"resource_status"`
	ResourceSharePercent   float64         `json:"resource_share_percent"`
	BudgetMode             string          `json:"budget_mode"`
	WindowKey              string          `json:"window_key"`
	BaselineUSD            float64         `json:"baseline_usd"`
	CycleMode              string          `json:"cycle_mode"`
	CycleDurationSeconds   int64           `json:"cycle_duration_seconds"`
	StartsAt               *string         `json:"starts_at"`
	EndsAt                 *string         `json:"ends_at"`
	CurrentCycleKey        string          `json:"current_cycle_key"`
	CurrentCycleStartAt    *string         `json:"current_cycle_start_at"`
	CurrentCycleEndAt      *string         `json:"current_cycle_end_at"`
	AllocationMode         string          `json:"allocation_mode"`
	RecalcIntervalMinutes  int             `json:"recalc_interval_minutes"`
	ToleranceUSD           float64         `json:"tolerance_usd"`
	LastRecalcAt           *string         `json:"last_recalc_at"`
	EffectiveWindowUSD     float64         `json:"effective_window_usd"`
	EffectivePoolUSD       float64         `json:"effective_pool_usd"`
	PoolBasis              string          `json:"pool_basis"`
	WindowRemainingPercent *float64        `json:"window_remaining_percent"`
	TotalAssignedPercent   float64         `json:"total_assigned_percent"`
	TotalAllocatedUSD      float64         `json:"total_allocated_usd"`
	TotalUsedUSD           float64         `json:"total_used_usd"`
	TotalRemainingUSD      float64         `json:"total_remaining_usd"`
	Members                []PlanMemberRow `json:"members"`
	CreatedAt              string          `json:"created_at"`
	UpdatedAt              string          `json:"updated_at"`
}

type PlanLogItem struct {
	ID                 int      `json:"id"`
	PlanID             int      `json:"plan_id"`
	PlanName           string   `json:"plan_name"`
	UserID             int      `json:"user_id"`
	Username           string   `json:"username"`
	Action             string   `json:"action"`
	PreviousBalanceUSD *float64 `json:"previous_balance_usd"`
	TargetBalanceUSD   *float64 `json:"target_balance_usd"`
	NewBalanceUSD      *float64 `json:"new_balance_usd"`
	DeltaUSD           float64  `json:"delta_usd"`
	SharePercent       float64  `json:"share_percent"`
	ConsumedUSD        float64  `json:"consumed_usd"`
	PlanPoolUSD        float64  `json:"plan_pool_usd"`
	CycleKey           string   `json:"cycle_key"`
	Reason             string   `json:"reason"`
	CreatedAt          string   `json:"created_at"`
}

type PlanUserOption struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	IsAdmin  bool   `json:"is_admin"`
	Disabled bool   `json:"disabled"`
}

type PlanResourcesResponse struct {
	Resources []PoolResourceView `json:"resources"`
	Users     []PlanUserOption   `json:"users"`
}

type PlansStateResponse struct {
	Plans      []PlanRow            `json:"plans"`
	Logs       []PlanLogItem        `json:"logs"`
	RouterSync RouterSyncStatusView `json:"router_sync"`
	Resources  []PoolResourceView   `json:"resources"`
}

type UserPlanBrief struct {
	PlanID               int     `json:"plan_id"`
	PlanName             string  `json:"plan_name"`
	Description          string  `json:"description"`
	ResourceKey          string  `json:"resource_key"`
	ResourceKind         string  `json:"resource_kind"`
	ResourceProvider     string  `json:"resource_provider"`
	ResourceLabel        string  `json:"resource_label"`
	ResourceStatus       string  `json:"resource_status"`
	BudgetMode           string  `json:"budget_mode"`
	WindowKey            string  `json:"window_key"`
	CycleMode            string  `json:"cycle_mode"`
	CycleDurationSeconds int64   `json:"cycle_duration_seconds"`
	AllocationMode       string  `json:"allocation_mode"`
	SharePercent         float64 `json:"share_percent"`
	AllocatedUSD         float64 `json:"allocated_usd"`
	UsedUSD              float64 `json:"used_usd"`
	RemainingUSD         float64 `json:"remaining_usd"`
	ConsumedPercent      float64 `json:"consumed_percent"`
	Enabled              bool    `json:"enabled"`
	ActiveNow            bool    `json:"active_now"`
	Exhausted            bool    `json:"exhausted"`
	CurrentCycleStartAt  *string `json:"current_cycle_start_at"`
	CurrentCycleEndAt    *string `json:"current_cycle_end_at"`
	EffectivePoolUSD     float64 `json:"effective_pool_usd"`
	PoolBasis            string  `json:"pool_basis"`
	ResourceSharePercent float64 `json:"resource_share_percent"`
}

type CurrentUserPlansResponse struct {
	Plans             []UserPlanBrief `json:"plans"`
	Logs              []PlanLogItem   `json:"logs"`
	ActivePlanCount   int             `json:"active_plan_count"`
	EligiblePlanCount int             `json:"eligible_plan_count"`
	TotalAllocatedUSD float64         `json:"total_allocated_usd"`
	TotalUsedUSD      float64         `json:"total_used_usd"`
	TotalRemainingUSD float64         `json:"total_remaining_usd"`
}

type planMemberInput struct {
	UserID          int     `json:"user_id"`
	SharePercent    float64 `json:"share_percent"`
	FixedBalanceUSD float64 `json:"fixed_balance_usd"`
}

type planSavePayload struct {
	Name                  string            `json:"name"`
	Description           string            `json:"description"`
	Enabled               *bool             `json:"enabled"`
	ResourceKey           string            `json:"resource_key"`
	ResourceSharePercent  float64           `json:"resource_share_percent"`
	BudgetMode            string            `json:"budget_mode"`
	WindowKey             string            `json:"window_key"`
	BaselineUSD           float64           `json:"baseline_usd"`
	CycleMode             string            `json:"cycle_mode"`
	CycleDurationSeconds  int64             `json:"cycle_duration_seconds"`
	StartsAt              *string           `json:"starts_at"`
	EndsAt                *string           `json:"ends_at"`
	AllocationMode        string            `json:"allocation_mode"`
	RecalcIntervalMinutes int               `json:"recalc_interval_minutes"`
	ToleranceUSD          float64           `json:"tolerance_usd"`
	Members               []planMemberInput `json:"members"`
}

type planRecord struct {
	ID                    int
	Name                  string
	Description           string
	Enabled               bool
	ResourceKey           string
	ResourceKind          string
	ResourceProvider      string
	ResourceLabel         string
	ResourceSharePercent  float64
	BudgetMode            string
	WindowKey             string
	BaselineUSD           float64
	CycleMode             string
	CycleDurationSeconds  int64
	StartsAt              *time.Time
	EndsAt                *time.Time
	CurrentCycleKey       string
	CurrentCycleStartAt   *time.Time
	CurrentCycleEndAt     *time.Time
	AllocationMode        string
	RecalcIntervalMinutes int
	ToleranceUSD          float64
	LastRecalcAt          *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type planMemberRecord struct {
	ID              int
	PlanID          int
	UserID          int
	Username        string
	Nickname        string
	IsAdmin         bool
	Disabled        bool
	SharePercent    float64
	FixedBalanceUSD float64
	AllocatedUSD    float64
	UsedUSD         float64
	CycleKey        string
	Exhausted       bool
	UpdatedAt       time.Time
}

func openAICompatibleProviderKey(name string) string {
	return pool.OpenAICompatibleProviderKey(name)
}

func mustParseDBTime(raw string) time.Time {
	if t, ok := parseDBTime(raw); ok {
		return t
	}
	return time.Time{}
}

func planMapInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func planMapFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

// notifyUsageObservers runs on every newly persisted usage record:
// 1. Feeds inspectable credential activity into the account inspection scheduler.
// 2. Updates pool_resource_windows cost/forecast incrementally in O(1).
func (a *App) notifyUsageObservers(ctx context.Context, record UsageRecord) {
	a.notifyUsageObserversWithPrices(ctx, record, nil)
}

func (a *App) notifyUsageObserversWithPrices(ctx context.Context, record UsageRecord, cachedPrices *map[[2]string]ModelPrice) {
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
	if a.inspection != nil && authIndex != "" && a.adapters().For(provider).Capabilities().Inspection {
		a.inspection.RecordActivity(authIndex, reqID)
	}
	if authIndex != "" {
		deltas := a.computePoolWindowDeltas(ctx, record, cachedPrices)
		if len(deltas) > 0 {
			a.applyPoolWindowDeltasTx(ctx, nil, deltas, dbTime(time.Now()))
		}
	}
}

// PlanRunner periodically reconciles plan cycles, dynamic window forecasts,
// and member balance conversions, then pushes router rule changes to CPA.
type PlanRunner struct {
	app    *App
	mu     sync.Mutex
	wakeCh chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewPlanRunner(app *App) *PlanRunner {
	return &PlanRunner{
		app:    app,
		wakeCh: make(chan struct{}, 1),
	}
}

func (r *PlanRunner) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()
	r.wg.Add(1)
	go r.loop(ctx)
}

func (r *PlanRunner) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.Wake()
	r.wg.Wait()
}

func (r *PlanRunner) Wake() {
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *PlanRunner) loop(ctx context.Context) {
	defer r.wg.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		_, _ = r.app.reconcileAllPlans(runCtx, false, "定时周期重算")
		cancel()

		interval := r.app.nextPlanRecalcInterval(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (a *App) nextPlanRecalcInterval(ctx context.Context) time.Duration {
	var minMinutes sql.NullInt64
	_ = a.readConn().QueryRowContext(ctx, `SELECT MIN(recalc_interval_minutes) FROM plans WHERE enabled = 1`).Scan(&minMinutes)
	if !minMinutes.Valid || minMinutes.Int64 <= 0 {
		return 5 * time.Minute
	}
	d := time.Duration(minMinutes.Int64) * time.Minute
	if d < time.Minute {
		return time.Minute
	}
	if d > 15*time.Minute {
		return 15 * time.Minute
	}
	return d
}

func (a *App) loadPlanMembersByPlan(ctx context.Context, planID int) ([]planMemberRecord, error) {
	rows, err := a.readConn().QueryContext(ctx, `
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
		b := mathRound(math.Max(0, plan.BaselineUSD), 4)
		return b, mathRound(b*(share/100.0), 4), "fixed_budget", nil
	}

	resWindows := windowsByRes[plan.ResourceKey]
	if plan.WindowKey == PlanWindowMonthly {
		if w, ok := resWindows[PlanWindowMonthly]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = w.ForecastTotalUSD
				basis = nonBlank(w.ForecastBasis, "quota")
			}
		} else if w, ok := resWindows[PlanWindowWeekly]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = mathRound(w.ForecastTotalUSD*(30.0/7.0), 4)
				basis = "weekly_extrapolated"
			}
		} else if w, ok := resWindows[PlanWindowDaily]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = mathRound(w.ForecastTotalUSD*30.0, 4)
				basis = "daily_extrapolated"
			}
		}
	} else if plan.WindowKey != "" && plan.WindowKey != PlanWindowNone {
		if w, ok := resWindows[plan.WindowKey]; ok {
			r := w.RemainingPercent
			remPercent = &r
			if w.ForecastTotalUSD > 0 {
				windowUSD = w.ForecastTotalUSD
				basis = nonBlank(w.ForecastBasis, "quota")
			}
		}
	}

	if windowUSD <= 0 {
		windowUSD = mathRound(math.Max(0, plan.BaselineUSD), 4)
		basis = "baseline"
	}
	poolUSD = mathRound(windowUSD*(share/100.0), 4)
	return windowUSD, poolUSD, basis, remPercent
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
	now = now.In(appTimeLocation)
	switch plan.CycleMode {
	case PlanCycleOneTime:
		if plan.StartsAt != nil {
			startAt = plan.StartsAt.In(appTimeLocation)
		} else {
			startAt = plan.CreatedAt.In(appTimeLocation)
		}
		if plan.EndsAt != nil {
			endAt = plan.EndsAt.In(appTimeLocation)
		} else {
			endAt = startAt
		}
		cycleKey = fmt.Sprintf("one_time:%d:%d", startAt.Unix(), endAt.Unix())
		active = !now.Before(startAt) && now.Before(endAt)
		return cycleKey, startAt, endAt, active

	case PlanCycleFollowResource:
		if plan.WindowKey != "" && plan.WindowKey != PlanWindowNone && plan.WindowKey != PlanWindowMonthly {
			if w, ok := windowsByRes[plan.ResourceKey][plan.WindowKey]; ok && w.ResetAtMS > 0 {
				obsEnd := time.UnixMilli(w.ResetAtMS).In(appTimeLocation)
				periodSec := w.PeriodSeconds
				if periodSec <= 0 {
					periodSec = defaultPeriodSecondsForWindow(plan.WindowKey)
				}
				obsStart := obsEnd.Add(-time.Duration(periodSec) * time.Second)
				if w.CycleStartMS > 0 {
					obsStart = time.UnixMilli(w.CycleStartMS).In(appTimeLocation)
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
							curStart = plan.CurrentCycleStartAt.In(appTimeLocation)
						}
						return plan.CurrentCycleKey, curStart, *plan.CurrentCycleEndAt, true
					}
				}
				cycleKey = fmt.Sprintf("res:%s:%d", plan.WindowKey, obsEnd.Unix())
				return cycleKey, obsStart, obsEnd, true
			}
		}
		// Fallback before first resource window observation: step fixed window duration.
		anchor := plan.CreatedAt.In(appTimeLocation)
		if plan.StartsAt != nil {
			anchor = plan.StartsAt.In(appTimeLocation)
		}
		durSec := plan.CycleDurationSeconds
		if durSec <= 0 {
			durSec = defaultPeriodSecondsForWindow(plan.WindowKey)
		}
		startAt, endAt = stepFixedCycle(anchor, now, durSec, false)
		cycleKey = fmt.Sprintf("res_fallback:%s:%d", plan.WindowKey, startAt.Unix())
		return cycleKey, startAt, endAt, true

	default: // PlanCycleFixedCycle
		anchor := plan.CreatedAt.In(appTimeLocation)
		if plan.StartsAt != nil {
			anchor = plan.StartsAt.In(appTimeLocation)
		}
		isMonthly := plan.WindowKey == PlanWindowMonthly
		if plan.StartsAt != nil && now.Before(anchor) {
			endAt = advanceCycleEnd(anchor, plan.CycleDurationSeconds, isMonthly)
			cycleKey = fmt.Sprintf("fixed:%d", anchor.Unix())
			return cycleKey, anchor, endAt, false
		}
		if plan.EndsAt != nil && !now.Before(plan.EndsAt.In(appTimeLocation)) {
			startAt, endAt = stepFixedCycle(anchor, plan.EndsAt.In(appTimeLocation).Add(-time.Second), plan.CycleDurationSeconds, isMonthly)
			cycleKey = fmt.Sprintf("fixed:%d", startAt.Unix())
			return cycleKey, startAt, endAt, false
		}
		startAt, endAt = stepFixedCycle(anchor, now, plan.CycleDurationSeconds, isMonthly)
		cycleKey = fmt.Sprintf("fixed:%d", startAt.Unix())
		return cycleKey, startAt, endAt, true
	}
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
	id, name, description, enabled,
	resource_key, resource_kind, resource_provider, resource_label, resource_share_percent,
	budget_mode, window_key, baseline_usd, cycle_mode, cycle_duration_seconds,
	CAST(starts_at AS TEXT), CAST(ends_at AS TEXT),
	current_cycle_key, CAST(current_cycle_start_at AS TEXT), CAST(current_cycle_end_at AS TEXT),
	allocation_mode, recalc_interval_minutes, tolerance_usd,
	CAST(last_recalc_at AS TEXT), CAST(created_at AS TEXT), CAST(updated_at AS TEXT)
`

func scanPlanRecord(scanner interface{ Scan(...any) error }) (planRecord, error) {
	var p planRecord
	var startsAt, endsAt, curStart, curEnd, lastRecalc sql.NullString
	var createdAt, updatedAt string
	if err := scanner.Scan(
		&p.ID, &p.Name, &p.Description, &p.Enabled,
		&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
		&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
		&startsAt, &endsAt,
		&p.CurrentCycleKey, &curStart, &curEnd,
		&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD,
		&lastRecalc, &createdAt, &updatedAt,
	); err != nil {
		return planRecord{}, err
	}
	p.StartsAt = timePtr(startsAt)
	p.EndsAt = timePtr(endsAt)
	p.CurrentCycleStartAt = timePtr(curStart)
	p.CurrentCycleEndAt = timePtr(curEnd)
	p.LastRecalcAt = timePtr(lastRecalc)
	p.CreatedAt = mustParseDBTime(createdAt)
	p.UpdatedAt = mustParseDBTime(updatedAt)
	return p, nil
}

func (a *App) loadAllPlanRecords(ctx context.Context) ([]planRecord, map[int][]planMemberRecord, error) {
	rows, err := a.readConn().QueryContext(ctx, `SELECT `+planSelectColumns+` FROM plans ORDER BY id ASC`)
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

	mRows, err := a.readConn().QueryContext(ctx, `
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

func (a *App) reconcileAllPlans(ctx context.Context, forceNoTolerance bool, reason string) (int, error) {
	a.refreshResourceWindowsIfNeeded(ctx)

	a.runtime().UsageMu.Lock()
	changed, routerDirty, err := a.reconcileAllPlansLocked(ctx, forceNoTolerance, reason)
	a.runtime().UsageMu.Unlock()
	if err != nil {
		return 0, err
	}
	if routerDirty {
		a.bumpRouterRulesAndPushAsync(ctx)
	}
	return changed, nil
}

func (a *App) refreshResourceWindowsIfNeeded(ctx context.Context) {
	if a.runtime().PoolGW == nil {
		cfg, err := a.loadConfig(ctx)
		if err != nil || strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
			return
		}
	}
	rows, err := a.readConn().QueryContext(ctx, `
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
	_ = a.readConn().QueryRowContext(ctx, `SELECT MAX(CAST(observed_at AS TEXT)) FROM pool_resource_windows`).Scan(&latestObs)
	if latestObs.Valid {
		if t, ok := parseDBTime(latestObs.String); ok && time.Since(t) < 2*time.Minute {
			return
		}
	}
	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return
	}
	items, _ := a.credentialInventory(ctx)
	itemByKey := map[string]credentialItem{}
	for _, it := range items {
		nr := a.normalizeCredentialItemToPool(it)
		itemByKey[nr.ResourceKey] = it
	}
	for key := range neededKeys {
		res, ok := resByKey[key]
		if !ok || res.Kind != pool.KindCredential || res.Status == pool.StatusDisabled || res.Status == pool.StatusMissing {
			continue
		}
		if it, hasItem := itemByKey[key]; hasItem && !it.Disabled {
			if _, err := a.credentialQuota(ctx, it); err == nil {
				continue
			}
		}
		if obsWindows, obsErr := a.adapters().ObserveWindows(ctx, a.gateway(), res); obsErr == nil && len(obsWindows) > 0 {
			_ = a.observePoolResourceWindows(ctx, res, obsWindows, nil, nil, time.Now())
		}
	}
}

func (a *App) reconcileAllPlansLocked(ctx context.Context, forceNoTolerance bool, reason string) (int, bool, error) {
	plans, membersByPlan, err := a.loadAllPlanRecords(ctx)
	if err != nil {
		return 0, false, err
	}
	if len(plans) == 0 {
		return 0, false, nil
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return 0, false, err
	}
	now := time.Now()
	totalChanged := 0
	anyRouterDirty := false
	for _, plan := range plans {
		changed, dirty, err := a.reconcileSinglePlanLocked(ctx, plan, membersByPlan[plan.ID], windowsByRes, now, forceNoTolerance, reason)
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

func (a *App) reconcileSinglePlanLocked(
	ctx context.Context,
	plan planRecord,
	members []planMemberRecord,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
	forceNoTolerance bool,
	reason string,
) (int, bool, error) {
	nowStr := dbTime(now)
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(plan, windowsByRes, now)
	rolledOver := plan.CurrentCycleKey != "" && plan.CurrentCycleKey != cycleKey
	bootstrapped := plan.CurrentCycleKey == ""
	_, poolUSD, _, _ := computePlanEffectivePool(plan, windowsByRes)

	needPlanCycleUpdate := rolledOver || bootstrapped || plan.CurrentCycleStartAt == nil || plan.CurrentCycleEndAt == nil || !plan.CurrentCycleEndAt.Equal(cycleEnd)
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
			target = mathRound(math.Max(0, m.FixedBalanceUSD), 2)
		} else {
			target = mathRound(math.Max(0, poolUSD*(m.SharePercent/100.0)), 2)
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

	tx, err := a.db.BeginTx(ctx, nil)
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
		`, cycleKey, dbTime(cycleStart), dbTime(cycleEnd), nowStr, nowStr, plan.ID); err != nil {
			return 0, false, err
		}
		if rolledOver {
			routerDirty = true
			a.insertPlanLogTx(ctx, tx, plan.ID, plan.Name, 0, "", "cycle_rollover", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("计划进入新周期 (%s)", cycleKey), nowStr)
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
		`, u.nextAllocated, mathRound(u.used, 8), cycleKey, u.nextExhausted, nowStr, m.ID); err != nil {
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
			delta := mathRound(u.nextAllocated-m.AllocatedUSD, 4)
			action := "recalc"
			if rolledOver {
				action = "cycle_reset"
			}
			a.insertPlanLogTx(ctx, tx, plan.ID, plan.Name, m.UserID, m.Username, action, &prev, &tgt, &next, delta, m.SharePercent, u.used, poolUSD, cycleKey, reason, nowStr)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	committed = true
	if changed > 0 || rolledOver {
		a.invalidateRouterSnapshotCache()
	}
	return changed, routerDirty, nil
}

func (a *App) insertPlanLogTx(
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
		quotaAmountArg(prevBal), quotaAmountArg(targetBal), quotaAmountArg(newBal), mathRound(delta, 4),
		mathRound(sharePercent, 4), mathRound(consumedUSD, 6), mathRound(planPoolUSD, 4), cycleKey, reason, nowStr,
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

func (a *App) applyPlanChargeWithPrices(ctx context.Context, record UsageRecord, cachedPrices *map[[2]string]ModelPrice) error {
	return a.applyPlanChargeInternal(ctx, record, cachedPrices, false, false)
}

// settleUsageAfterInsertWithPrices runs plan charging, quota_settled=1 marking, and
// pool_resource_windows incremental updates inside a single SQLite write transaction.
func (a *App) settleUsageAfterInsertWithPrices(ctx context.Context, record UsageRecord, cachedPrices *map[[2]string]ModelPrice) error {
	return a.applyPlanChargeInternal(ctx, record, cachedPrices, true, true)
}

func (a *App) applyPlanChargeInternal(ctx context.Context, record UsageRecord, cachedPrices *map[[2]string]ModelPrice, markSettled, updateWindows bool) error {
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

	if updateWindows && a.inspection != nil && authIndex != "" && a.adapters().For(provider).Capabilities().Inspection {
		reqID := ""
		if record.RequestID != nil {
			reqID = strings.TrimSpace(*record.RequestID)
		}
		a.inspection.RecordActivity(authIndex, reqID)
	}

	commitNoPlanMatch := func() error {
		var deltas []poolWindowDelta
		if updateWindows && authIndex != "" {
			deltas = a.computePoolWindowDeltas(ctx, record, cachedPrices)
		}
		if len(deltas) == 0 {
			if markSettled {
				_, err := a.db.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID)
				return err
			}
			return nil
		}
		tx, err := a.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if markSettled {
			if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID); err != nil {
				return err
			}
		}
		a.applyPoolWindowDeltasTx(ctx, tx, deltas, dbTime(time.Now()))
		return tx.Commit()
	}

	userID, username, ok, err := a.resolveUsageRecordUser(ctx, record)
	if err != nil {
		return err
	}
	if !ok {
		return commitNoPlanMatch()
	}

	rows, err := a.readConn().QueryContext(ctx, `
		SELECT p.id, p.name, p.description, p.enabled,
		       p.resource_key, p.resource_kind, p.resource_provider, p.resource_label, p.resource_share_percent,
		       p.budget_mode, p.window_key, p.baseline_usd, p.cycle_mode, p.cycle_duration_seconds,
		       CAST(p.starts_at AS TEXT), CAST(p.ends_at AS TEXT),
		       p.current_cycle_key, CAST(p.current_cycle_start_at AS TEXT), CAST(p.current_cycle_end_at AS TEXT),
		       p.allocation_mode, p.recalc_interval_minutes, p.tolerance_usd,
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
			&p.ID, &p.Name, &p.Description, &p.Enabled,
			&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
			&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
			&startsAt, &endsAt,
			&p.CurrentCycleKey, &curStart, &curEnd,
			&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD,
			&lastRecalc, &createdAt, &updatedAt,
			&m.ID, &m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD, &m.CycleKey, &m.Exhausted,
		); err != nil {
			rows.Close()
			return err
		}
		p.StartsAt = timePtr(startsAt)
		p.EndsAt = timePtr(endsAt)
		p.CurrentCycleStartAt = timePtr(curStart)
		p.CurrentCycleEndAt = timePtr(curEnd)
		p.LastRecalcAt = timePtr(lastRecalc)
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

	resByKey, _, err := a.loadPoolResourcesMap(ctx)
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
		if !a.adapters().MatchUsage(res, usageIdent) {
			continue
		}
		if !planAllowsUsageTimestamp(c.plan, record.Timestamp) {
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
	windowsByRes, _ := a.loadPoolResourceWindowsForKeys(ctx, neededResKeys)

	activeCandidates := make([]candidateMatch, 0, len(candidates))
	for i := range candidates {
		c := candidates[i]
		c.cycleKey, c.cycleStart, c.cycleEnd, c.active = resolvePlanCycle(c.plan, windowsByRes, now)
		if !c.active && (c.plan.CycleMode == PlanCycleOneTime || c.plan.CycleMode == PlanCycleFixedCycle) {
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
	sort.Slice(activeCandidates, func(i, j int) bool {
		if activeCandidates[i].effectiveExhausted != activeCandidates[j].effectiveExhausted {
			return !activeCandidates[i].effectiveExhausted
		}
		if !activeCandidates[i].cycleEnd.Equal(activeCandidates[j].cycleEnd) {
			return activeCandidates[i].cycleEnd.Before(activeCandidates[j].cycleEnd)
		}
		return activeCandidates[i].plan.ID < activeCandidates[j].plan.ID
	})
	matched := &activeCandidates[0]
	cycleKey := matched.cycleKey
	cycleStart := matched.cycleStart
	cycleEnd := matched.cycleEnd

	if matched.plan.CurrentCycleKey != cycleKey || matched.member.CycleKey != cycleKey {
		planMembers, err := a.loadPlanMembersByPlan(ctx, matched.plan.ID)
		if err == nil {
			_, _, _ = a.reconcileSinglePlanLocked(ctx, matched.plan, planMembers, windowsByRes, now, true, "记账前周期切换")
			_ = a.db.QueryRowContext(ctx, `SELECT allocated_usd, used_usd, cycle_key, exhausted FROM plan_members WHERE id = ?`, matched.member.ID).Scan(&matched.member.AllocatedUSD, &matched.member.UsedUSD, &matched.member.CycleKey, &matched.member.Exhausted)
		}
	} else if matched.plan.CurrentCycleStartAt == nil || matched.plan.CurrentCycleEndAt == nil {
		_, _ = a.db.ExecContext(ctx, `UPDATE plans SET current_cycle_key = ?, current_cycle_start_at = ?, current_cycle_end_at = ? WHERE id = ?`, cycleKey, dbTime(cycleStart), dbTime(cycleEnd), matched.plan.ID)
	}

	var existing int
	err = a.readConn().QueryRowContext(ctx, `SELECT id FROM plan_charges WHERE dedupe_key = ? AND plan_member_id = ?`, record.DedupeKey, matched.member.ID).Scan(&existing)
	if err == nil {
		return commitNoPlanMatch()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	prices, err := a.loadPriceMapOnce(ctx, cachedPrices)
	if err != nil {
		return err
	}
	amount, unpriced := recordCost(record, prices)
	amount = mathRound(amount, 8)
	nextUsed := matched.member.UsedUSD
	if !unpriced && amount > 0 {
		nextUsed = mathRound(nextUsed+amount, 8)
	}
	wasExhausted := matched.member.Exhausted
	nextExhausted := matched.member.AllocatedUSD <= 0 || nextUsed >= matched.member.AllocatedUSD
	nowStr := dbTime(now)

	var windowDeltas []poolWindowDelta
	if updateWindows && authIndex != "" {
		windowDeltas = a.computePoolWindowDeltas(ctx, record, cachedPrices)
	}

	tx, err := a.db.BeginTx(ctx, nil)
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
		if isUniqueConstraintError(err) {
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
		a.insertPlanLogTx(ctx, tx, matched.plan.ID, matched.plan.Name, userID, username, "exhausted", &alloc, &alloc, &alloc, 0, matched.member.SharePercent, nextUsed, poolUSD, cycleKey, "计划当前周期余额已耗尽，自动暂停该计划路由权限", nowStr)
	}
	if markSettled {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID); err != nil {
			return err
		}
	}
	if len(windowDeltas) > 0 {
		a.applyPoolWindowDeltasTx(ctx, tx, windowDeltas, nowStr)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true

	if !wasExhausted && nextExhausted {
		a.bumpRouterRulesAndPushAsync(ctx)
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

func (a *App) resolveUsageRecordUser(ctx context.Context, record UsageRecord) (int, string, bool, error) {
	if record.UsageUsername != nil && strings.TrimSpace(*record.UsageUsername) != "" {
		user, err := a.userByUsername(ctx, *record.UsageUsername)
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
		err := a.readConn().QueryRowContext(ctx, `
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

func buildPlanRow(
	plan planRecord,
	members []planMemberRecord,
	resByKey map[string]pool.PoolResource,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
) PlanRow {
	windowUSD, poolUSD, basis, remPct := computePlanEffectivePool(plan, windowsByRes)
	cycleKey, cycleStart, cycleEnd, active := resolvePlanCycle(plan, windowsByRes, now)
	activeNow := plan.Enabled && active

	resStatus := pool.StatusActive
	resLabel := plan.ResourceLabel
	if res, ok := resByKey[plan.ResourceKey]; ok {
		resStatus = res.Status
		if strings.TrimSpace(res.DisplayName) != "" {
			resLabel = res.DisplayName
		}
	} else {
		resStatus = pool.StatusMissing
	}

	memberRows := make([]PlanMemberRow, 0, len(members))
	totalShare := 0.0
	totalAlloc := 0.0
	totalUsed := 0.0
	for _, m := range members {
		used := m.UsedUSD
		if m.CycleKey != "" && m.CycleKey != cycleKey {
			used = 0
		}
		alloc := m.AllocatedUSD
		rem := mathRound(math.Max(0, alloc-used), 4)
		consumedPct := 0.0
		if alloc > 0 {
			consumedPct = mathRound(math.Min(100, (used/alloc)*100.0), 2)
		}
		exhausted := alloc <= 0 || used >= alloc
		totalShare += m.SharePercent
		totalAlloc += alloc
		totalUsed += used
		memberRows = append(memberRows, PlanMemberRow{
			ID:              m.ID,
			PlanID:          m.PlanID,
			UserID:          m.UserID,
			Username:        m.Username,
			Nickname:        m.Nickname,
			IsAdmin:         m.IsAdmin,
			Disabled:        m.Disabled,
			SharePercent:    mathRound(m.SharePercent, 2),
			FixedBalanceUSD: mathRound(m.FixedBalanceUSD, 2),
			AllocatedUSD:    mathRound(alloc, 2),
			UsedUSD:         mathRound(used, 4),
			RemainingUSD:    rem,
			ConsumedPercent: consumedPct,
			CycleKey:        nonBlank(m.CycleKey, cycleKey),
			Exhausted:       exhausted,
			UpdatedAt:       apiDateTime(m.UpdatedAt),
		})
	}
	startStr := apiDateTime(cycleStart)
	endStr := apiDateTime(cycleEnd)
	return PlanRow{
		ID:                     plan.ID,
		Name:                   plan.Name,
		Description:            plan.Description,
		Enabled:                plan.Enabled,
		ActiveNow:              activeNow,
		ResourceKey:            plan.ResourceKey,
		ResourceKind:           plan.ResourceKind,
		ResourceProvider:       plan.ResourceProvider,
		ResourceLabel:          nonBlank(resLabel, plan.ResourceKey),
		ResourceStatus:         resStatus,
		ResourceSharePercent:   mathRound(plan.ResourceSharePercent, 2),
		BudgetMode:             plan.BudgetMode,
		WindowKey:              plan.WindowKey,
		BaselineUSD:            mathRound(plan.BaselineUSD, 2),
		CycleMode:              plan.CycleMode,
		CycleDurationSeconds:   plan.CycleDurationSeconds,
		StartsAt:               apiDateTimePtr(plan.StartsAt),
		EndsAt:                 apiDateTimePtr(plan.EndsAt),
		CurrentCycleKey:        cycleKey,
		CurrentCycleStartAt:    &startStr,
		CurrentCycleEndAt:      &endStr,
		AllocationMode:         plan.AllocationMode,
		RecalcIntervalMinutes:  plan.RecalcIntervalMinutes,
		ToleranceUSD:           mathRound(plan.ToleranceUSD, 2),
		LastRecalcAt:           apiDateTimePtr(plan.LastRecalcAt),
		EffectiveWindowUSD:     mathRound(windowUSD, 2),
		EffectivePoolUSD:       mathRound(poolUSD, 2),
		PoolBasis:              basis,
		WindowRemainingPercent: remPct,
		TotalAssignedPercent:   mathRound(totalShare, 2),
		TotalAllocatedUSD:      mathRound(totalAlloc, 2),
		TotalUsedUSD:           mathRound(totalUsed, 4),
		TotalRemainingUSD:      mathRound(math.Max(0, totalAlloc-totalUsed), 4),
		Members:                memberRows,
		CreatedAt:              apiDateTime(plan.CreatedAt),
		UpdatedAt:              apiDateTime(plan.UpdatedAt),
	}
}

func (a *App) loadPlansState(ctx context.Context) (PlansStateResponse, error) {
	plans, membersByPlan, err := a.loadAllPlanRecords(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	now := time.Now()
	planRows := make([]PlanRow, 0, len(plans))
	for _, p := range plans {
		planRows = append(planRows, buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now))
	}
	logs, err := a.loadPlanLogs(ctx, 200)
	if err != nil {
		return PlansStateResponse{}, err
	}
	syncView, err := a.loadRouterSyncStatusViewFromData(ctx, plans, membersByPlan, resByKey, windowsByRes, now)
	if err != nil {
		return PlansStateResponse{}, err
	}
	resourceViews, err := a.buildPoolResourceViews(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	return PlansStateResponse{
		Plans:      planRows,
		Logs:       logs,
		RouterSync: syncView,
		Resources:  resourceViews,
	}, nil
}

func (a *App) loadPlanLogs(ctx context.Context, limit int) ([]PlanLogItem, error) {
	if limit <= 0 || limit > planMaxLogs {
		limit = 200
	}
	rows, err := a.readConn().QueryContext(ctx, `
		SELECT id, plan_id, plan_name, user_id, username, action,
		       previous_balance_usd, target_balance_usd, new_balance_usd, delta_usd,
		       share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, CAST(created_at AS TEXT)
		FROM plan_logs
		ORDER BY id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlanLogItem{}
	for rows.Next() {
		var item PlanLogItem
		var prev, tgt, next sql.NullFloat64
		var createdAt string
		if err := rows.Scan(
			&item.ID, &item.PlanID, &item.PlanName, &item.UserID, &item.Username, &item.Action,
			&prev, &tgt, &next, &item.DeltaUSD,
			&item.SharePercent, &item.ConsumedUSD, &item.PlanPoolUSD, &item.CycleKey, &item.Reason, &createdAt,
		); err != nil {
			return nil, err
		}
		item.PreviousBalanceUSD = nullableFloat(prev)
		item.TargetBalanceUSD = nullableFloat(tgt)
		item.NewBalanceUSD = nullableFloat(next)
		if t, ok := parseDBTime(createdAt); ok {
			item.CreatedAt = apiDateTime(t)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (a *App) loadPlanLogsForUser(ctx context.Context, userID int, limit int) ([]PlanLogItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := a.readConn().QueryContext(ctx, `
		SELECT id, plan_id, plan_name, user_id, username, action,
		       previous_balance_usd, target_balance_usd, new_balance_usd, delta_usd,
		       share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, CAST(created_at AS TEXT)
		FROM plan_logs
		WHERE user_id = ?
		ORDER BY id DESC
		LIMIT ?
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlanLogItem{}
	for rows.Next() {
		var item PlanLogItem
		var prev, tgt, next sql.NullFloat64
		var createdAt string
		if err := rows.Scan(
			&item.ID, &item.PlanID, &item.PlanName, &item.UserID, &item.Username, &item.Action,
			&prev, &tgt, &next, &item.DeltaUSD,
			&item.SharePercent, &item.ConsumedUSD, &item.PlanPoolUSD, &item.CycleKey, &item.Reason, &createdAt,
		); err != nil {
			return nil, err
		}
		item.PreviousBalanceUSD = nullableFloat(prev)
		item.TargetBalanceUSD = nullableFloat(tgt)
		item.NewBalanceUSD = nullableFloat(next)
		if t, ok := parseDBTime(createdAt); ok {
			item.CreatedAt = apiDateTime(t)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (a *App) loadUserPlansBriefMap(ctx context.Context) (map[int][]UserPlanBrief, error) {
	plans, membersByPlan, err := a.loadAllPlanRecords(ctx)
	if err != nil {
		return nil, err
	}
	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return nil, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := map[int][]UserPlanBrief{}
	for _, p := range plans {
		row := buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now)
		for _, m := range row.Members {
			out[m.UserID] = append(out[m.UserID], UserPlanBrief{
				PlanID:               row.ID,
				PlanName:             row.Name,
				Description:          row.Description,
				ResourceKey:          row.ResourceKey,
				ResourceKind:         row.ResourceKind,
				ResourceProvider:     row.ResourceProvider,
				ResourceLabel:        row.ResourceLabel,
				ResourceStatus:       row.ResourceStatus,
				BudgetMode:           row.BudgetMode,
				WindowKey:            row.WindowKey,
				CycleMode:            row.CycleMode,
				CycleDurationSeconds: row.CycleDurationSeconds,
				AllocationMode:       row.AllocationMode,
				SharePercent:         m.SharePercent,
				AllocatedUSD:         m.AllocatedUSD,
				UsedUSD:              m.UsedUSD,
				RemainingUSD:         m.RemainingUSD,
				ConsumedPercent:      m.ConsumedPercent,
				Enabled:              row.Enabled,
				ActiveNow:            row.ActiveNow,
				Exhausted:            m.Exhausted,
				CurrentCycleStartAt:  row.CurrentCycleStartAt,
				CurrentCycleEndAt:    row.CurrentCycleEndAt,
				EffectivePoolUSD:     row.EffectivePoolUSD,
				PoolBasis:            row.PoolBasis,
				ResourceSharePercent: row.ResourceSharePercent,
			})
		}
	}
	return out, nil
}

func (a *App) currentUserPlansSummary(ctx context.Context, userID int) (CurrentUserPlansResponse, error) {
	rows, err := a.readConn().QueryContext(ctx, `
		SELECT p.id, p.name, p.description, p.enabled,
		       p.resource_key, p.resource_kind, p.resource_provider, p.resource_label, p.resource_share_percent,
		       p.budget_mode, p.window_key, p.baseline_usd, p.cycle_mode, p.cycle_duration_seconds,
		       CAST(p.starts_at AS TEXT), CAST(p.ends_at AS TEXT),
		       p.current_cycle_key, CAST(p.current_cycle_start_at AS TEXT), CAST(p.current_cycle_end_at AS TEXT),
		       p.allocation_mode, p.recalc_interval_minutes, p.tolerance_usd,
		       CAST(p.last_recalc_at AS TEXT), CAST(p.created_at AS TEXT), CAST(p.updated_at AS TEXT),
		       pm.id, pm.share_percent, pm.fixed_balance_usd, pm.allocated_usd, pm.used_usd,
		       pm.cycle_key, pm.exhausted, CAST(pm.updated_at AS TEXT)
		FROM plan_members pm
		JOIN plans p ON p.id = pm.plan_id
		WHERE pm.user_id = ?
		ORDER BY p.id ASC
	`, userID)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	defer rows.Close()

	type userPlanEntry struct {
		plan   planRecord
		member planMemberRecord
	}
	var entries []userPlanEntry
	var neededKeys []string
	for rows.Next() {
		var p planRecord
		var m planMemberRecord
		var startsAt, endsAt, curStart, curEnd, lastRecalc sql.NullString
		var createdAt, updatedAt, mUpdatedAt string
		if err := rows.Scan(
			&p.ID, &p.Name, &p.Description, &p.Enabled,
			&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
			&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
			&startsAt, &endsAt,
			&p.CurrentCycleKey, &curStart, &curEnd,
			&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD,
			&lastRecalc, &createdAt, &updatedAt,
			&m.ID, &m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD,
			&m.CycleKey, &m.Exhausted, &mUpdatedAt,
		); err != nil {
			return CurrentUserPlansResponse{}, err
		}
		p.StartsAt = timePtr(startsAt)
		p.EndsAt = timePtr(endsAt)
		p.CurrentCycleStartAt = timePtr(curStart)
		p.CurrentCycleEndAt = timePtr(curEnd)
		p.LastRecalcAt = timePtr(lastRecalc)
		p.CreatedAt = mustParseDBTime(createdAt)
		p.UpdatedAt = mustParseDBTime(updatedAt)
		m.PlanID = p.ID
		m.UserID = userID
		m.UpdatedAt = mustParseDBTime(mUpdatedAt)
		entries = append(entries, userPlanEntry{plan: p, member: m})
		if p.ResourceKey != "" {
			neededKeys = append(neededKeys, p.ResourceKey)
		}
	}
	if err := rows.Err(); err != nil {
		return CurrentUserPlansResponse{}, err
	}

	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	windowsByRes, err := a.loadPoolResourceWindowsForKeys(ctx, neededKeys)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	now := time.Now()
	items := make([]UserPlanBrief, 0, len(entries))
	resp := CurrentUserPlansResponse{}
	for _, entry := range entries {
		row := buildPlanRow(entry.plan, []planMemberRecord{entry.member}, resByKey, windowsByRes, now)
		if len(row.Members) == 0 {
			continue
		}
		m := row.Members[0]
		item := UserPlanBrief{
			PlanID:               row.ID,
			PlanName:             row.Name,
			Description:          row.Description,
			ResourceKey:          row.ResourceKey,
			ResourceKind:         row.ResourceKind,
			ResourceProvider:     row.ResourceProvider,
			ResourceLabel:        row.ResourceLabel,
			ResourceStatus:       row.ResourceStatus,
			BudgetMode:           row.BudgetMode,
			WindowKey:            row.WindowKey,
			CycleMode:            row.CycleMode,
			CycleDurationSeconds: row.CycleDurationSeconds,
			AllocationMode:       row.AllocationMode,
			SharePercent:         m.SharePercent,
			AllocatedUSD:         m.AllocatedUSD,
			UsedUSD:              m.UsedUSD,
			RemainingUSD:         m.RemainingUSD,
			ConsumedPercent:      m.ConsumedPercent,
			Enabled:              row.Enabled,
			ActiveNow:            row.ActiveNow,
			Exhausted:            m.Exhausted,
			CurrentCycleStartAt:  row.CurrentCycleStartAt,
			CurrentCycleEndAt:    row.CurrentCycleEndAt,
			EffectivePoolUSD:     row.EffectivePoolUSD,
			PoolBasis:            row.PoolBasis,
			ResourceSharePercent: row.ResourceSharePercent,
		}
		items = append(items, item)
		if item.ActiveNow {
			resp.ActivePlanCount++
			if !item.Exhausted && item.RemainingUSD > 0 {
				resp.EligiblePlanCount++
			}
			resp.TotalAllocatedUSD = mathRound(resp.TotalAllocatedUSD+item.AllocatedUSD, 2)
			resp.TotalUsedUSD = mathRound(resp.TotalUsedUSD+item.UsedUSD, 4)
			resp.TotalRemainingUSD = mathRound(resp.TotalRemainingUSD+item.RemainingUSD, 4)
		}
	}
	userLogs, err := a.loadPlanLogsForUser(ctx, userID, 50)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	resp.Plans = items
	resp.Logs = userLogs
	return resp, nil
}

func (a *App) loadPlanResources(ctx context.Context) (PlanResourcesResponse, error) {
	// Best-effort live sync from CPA so newly added credentials/providers appear immediately.
	_, _ = a.syncPoolResources(ctx)

	resources, err := a.buildPoolResourceViews(ctx)
	if err != nil {
		return PlanResourcesResponse{}, err
	}
	users, err := a.allUsers(ctx)
	if err != nil {
		return PlanResourcesResponse{}, err
	}
	userOpts := make([]PlanUserOption, 0, len(users))
	for _, u := range users {
		userOpts = append(userOpts, PlanUserOption{
			UserID:   u.ID,
			Username: u.Username,
			Nickname: u.Nickname,
			IsAdmin:  u.IsAdmin,
			Disabled: u.DisabledAt != nil,
		})
	}
	sort.Slice(userOpts, func(i, j int) bool { return userOpts[i].UserID < userOpts[j].UserID })

	return PlanResourcesResponse{
		Resources: resources,
		Users:     userOpts,
	}, nil
}

func parseOptionalPlanTime(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	text := strings.TrimSpace(*raw)
	if t, ok := parseDBTime(text); ok {
		inLoc := t.In(appTimeLocation)
		return &inLoc, nil
	}
	return nil, validationError("时间格式无效，请使用 ISO-8601 格式")
}

func (a *App) validateAndNormalizePlanPayload(ctx context.Context, editingPlanID int, p planSavePayload) (planRecord, []planMemberInput, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" || len(name) > 160 {
		return planRecord{}, nil, validationError("计划名称不能为空且不能超过 160 个字符")
	}
	enabled := true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	allocMode := strings.TrimSpace(p.AllocationMode)
	if allocMode != PlanAllocationPercent && allocMode != PlanAllocationFixed {
		return planRecord{}, nil, validationError("分配模式必须是占比模式 (percent) 或固定余额模式 (fixed)")
	}
	recalcMin := p.RecalcIntervalMinutes
	if recalcMin <= 0 {
		recalcMin = 5
	}
	if recalcMin > 1440 {
		recalcMin = 1440
	}
	tolerance := p.ToleranceUSD
	if math.IsNaN(tolerance) || math.IsInf(tolerance, 0) || tolerance < 0 {
		return planRecord{}, nil, validationError("金额容差不能为负数")
	}
	startsAt, err := parseOptionalPlanTime(p.StartsAt)
	if err != nil {
		return planRecord{}, nil, err
	}
	endsAt, err := parseOptionalPlanTime(p.EndsAt)
	if err != nil {
		return planRecord{}, nil, err
	}

	resourceKey := strings.TrimSpace(p.ResourceKey)
	if resourceKey == "" {
		return planRecord{}, nil, validationError("请选择要绑定的资源（凭证或 AI 供应商）")
	}
	res, found, err := a.loadPoolResourceByKey(ctx, resourceKey)
	if err != nil {
		return planRecord{}, nil, err
	}
	if !found {
		// Try one live sync in case the resource was just added in CPA.
		if _, syncErr := a.syncPoolResources(ctx); syncErr == nil {
			res, found, err = a.loadPoolResourceByKey(ctx, resourceKey)
			if err != nil {
				return planRecord{}, nil, err
			}
		}
	}
	if !found {
		return planRecord{}, nil, validationError("所选资源不存在于资源池，请先同步资源池")
	}

	share := p.ResourceSharePercent
	if share == 0 && res.Kind == pool.KindProvider {
		share = 100
	}
	if math.IsNaN(share) || math.IsInf(share, 0) || share <= 0 || share > 100 {
		return planRecord{}, nil, validationError("资源占比必须在 (0, 100] 范围内")
	}
	share = mathRound(share, 2)
	if enabled && res.Kind == pool.KindCredential {
		var otherSum float64
		if err := a.readConn().QueryRowContext(ctx, `
			SELECT COALESCE(SUM(resource_share_percent), 0)
			FROM plans
			WHERE enabled = 1 AND resource_key = ? AND id <> ?
		`, resourceKey, editingPlanID).Scan(&otherSum); err != nil {
			return planRecord{}, nil, err
		}
		if otherSum+share > 100.0001 {
			return planRecord{}, nil, validationError(fmt.Sprintf("该凭证资源已分配 %.2f%%，加上本次 %.2f%% 将超过 100%%", otherSum, share))
		}
	}

	budgetMode := strings.TrimSpace(p.BudgetMode)
	if budgetMode == "" {
		if res.Capabilities.WindowQuota {
			budgetMode = PlanBudgetWindowForecast
		} else {
			budgetMode = PlanBudgetFixed
		}
	}
	if budgetMode != PlanBudgetWindowForecast && budgetMode != PlanBudgetFixed {
		return planRecord{}, nil, validationError("预算模式必须是窗口推测 (window_forecast) 或固定总额 (fixed)")
	}
	if budgetMode == PlanBudgetWindowForecast && !res.Capabilities.WindowQuota {
		return planRecord{}, nil, validationError("当前资源不支持官方窗口额度推测，请选择固定总额 (fixed) 模式")
	}

	windowKey := strings.TrimSpace(p.WindowKey)
	if budgetMode == PlanBudgetFixed {
		if windowKey == "" {
			windowKey = PlanWindowNone
		}
		if math.IsNaN(p.BaselineUSD) || math.IsInf(p.BaselineUSD, 0) || p.BaselineUSD < 0 {
			return planRecord{}, nil, validationError("固定总额不能小于 0")
		}
	} else {
		if windowKey == "" || windowKey == PlanWindowNone {
			return planRecord{}, nil, validationError("窗口推测模式必须选择对应窗口（如 5h / daily / weekly / monthly）")
		}
		if math.IsNaN(p.BaselineUSD) || math.IsInf(p.BaselineUSD, 0) || p.BaselineUSD <= 0 {
			return planRecord{}, nil, validationError("窗口推测模式必须填写大于 0 的额度基线（作为无观测推测时的保底额度）")
		}
	}

	cm := strings.TrimSpace(p.CycleMode)
	var cycleDur int64
	switch cm {
	case PlanCycleOneTime:
		if startsAt == nil || endsAt == nil || !endsAt.After(*startsAt) {
			return planRecord{}, nil, validationError("单次时间段周期必须填写有效的开始和结束时间，且结束时间晚于开始时间")
		}
		cycleDur = int64(endsAt.Sub(*startsAt).Seconds())
	case PlanCycleFixedCycle:
		if p.CycleDurationSeconds > 0 {
			if p.CycleDurationSeconds < 300 {
				return planRecord{}, nil, validationError("固定循环周期不能短于 5 分钟 (300 秒)")
			}
			cycleDur = p.CycleDurationSeconds
		} else if windowKey != "" && windowKey != PlanWindowNone {
			cycleDur = defaultPeriodSecondsForWindow(windowKey)
		} else {
			return planRecord{}, nil, validationError("固定循环周期必须填写有效的周期时长（至少 300 秒）")
		}
	case PlanCycleFollowResource:
		if !res.Capabilities.FollowCycle {
			return planRecord{}, nil, validationError("当前资源不支持跟随资源官方重置周期，请选择固定循环周期或单次时间段")
		}
		if windowKey == "" || windowKey == PlanWindowNone || windowKey == PlanWindowMonthly {
			return planRecord{}, nil, validationError("跟随资源周期模式需要绑定具体官方窗口（不支持月度外推窗口）")
		}
		cycleDur = defaultPeriodSecondsForWindow(windowKey)
	default:
		return planRecord{}, nil, validationError("周期模式必须是 one_time、fixed_cycle 或 follow_resource")
	}

	rec := planRecord{
		ID:                    editingPlanID,
		Name:                  name,
		Description:           strings.TrimSpace(p.Description),
		Enabled:               enabled,
		ResourceKey:           res.ResourceKey,
		ResourceKind:          res.Kind,
		ResourceProvider:      res.Provider,
		ResourceLabel:         nonBlank(res.DisplayName, res.ResourceKey),
		ResourceSharePercent:  share,
		BudgetMode:            budgetMode,
		WindowKey:             windowKey,
		BaselineUSD:           mathRound(p.BaselineUSD, 2),
		CycleMode:             cm,
		CycleDurationSeconds:  cycleDur,
		StartsAt:              startsAt,
		EndsAt:                endsAt,
		AllocationMode:        allocMode,
		RecalcIntervalMinutes: recalcMin,
		ToleranceUSD:          mathRound(tolerance, 4),
	}

	seenUsers := map[int]struct{}{}
	cleanMembers := make([]planMemberInput, 0, len(p.Members))
	totalShare := 0.0
	for _, m := range p.Members {
		if m.UserID <= 0 {
			continue
		}
		if _, dup := seenUsers[m.UserID]; dup {
			return planRecord{}, nil, validationError("同一计划内不能重复添加相同用户")
		}
		seenUsers[m.UserID] = struct{}{}
		var exists bool
		if err := a.readConn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ?)`, m.UserID).Scan(&exists); err != nil {
			return planRecord{}, nil, err
		}
		if !exists {
			return planRecord{}, nil, validationError(fmt.Sprintf("用户 ID %d 不存在", m.UserID))
		}
		if allocMode == PlanAllocationPercent {
			if math.IsNaN(m.SharePercent) || math.IsInf(m.SharePercent, 0) || m.SharePercent < 0 || m.SharePercent > 100 {
				return planRecord{}, nil, validationError("成员占比必须在 0 到 100 之间")
			}
			totalShare += m.SharePercent
			cleanMembers = append(cleanMembers, planMemberInput{
				UserID:       m.UserID,
				SharePercent: mathRound(m.SharePercent, 2),
			})
		} else {
			if math.IsNaN(m.FixedBalanceUSD) || math.IsInf(m.FixedBalanceUSD, 0) || m.FixedBalanceUSD < 0 {
				return planRecord{}, nil, validationError("成员固定余额不能小于 0")
			}
			cleanMembers = append(cleanMembers, planMemberInput{
				UserID:          m.UserID,
				FixedBalanceUSD: mathRound(m.FixedBalanceUSD, 2),
			})
		}
	}
	if allocMode == PlanAllocationPercent && totalShare > 100.0001 {
		return planRecord{}, nil, validationError(fmt.Sprintf("计划内成员占比之和为 %.2f%%，不能超过 100%%", totalShare))
	}

	return rec, cleanMembers, nil
}

func (a *App) createPlan(ctx context.Context, payload planSavePayload) (PlanRow, error) {
	a.runtime().UsageMu.Lock()
	rec, members, err := a.validateAndNormalizePlanPayload(ctx, 0, payload)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	now := time.Now()
	nowStr := dbTime(now)
	rec.CreatedAt = now
	rec.UpdatedAt = now
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(rec, windowsByRes, now)
	_, poolUSD, _, _ := computePlanEffectivePool(rec, windowsByRes)

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO plans (
			name, description, enabled,
			resource_key, resource_kind, resource_provider, resource_label, resource_share_percent,
			budget_mode, window_key, baseline_usd, cycle_mode, cycle_duration_seconds,
			starts_at, ends_at, current_cycle_key, current_cycle_start_at, current_cycle_end_at,
			allocation_mode, recalc_interval_minutes, tolerance_usd,
			last_recalc_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		rec.Name, rec.Description, rec.Enabled,
		rec.ResourceKey, rec.ResourceKind, rec.ResourceProvider, rec.ResourceLabel, rec.ResourceSharePercent,
		rec.BudgetMode, rec.WindowKey, rec.BaselineUSD, rec.CycleMode, rec.CycleDurationSeconds,
		dbTimePtr(rec.StartsAt), dbTimePtr(rec.EndsAt), cycleKey, dbTime(cycleStart), dbTime(cycleEnd),
		rec.AllocationMode, rec.RecalcIntervalMinutes, rec.ToleranceUSD,
		nowStr, nowStr, nowStr,
	)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	planID64, _ := res.LastInsertId()
	planID := int(planID64)

	for _, m := range members {
		var alloc float64
		if rec.AllocationMode == PlanAllocationFixed {
			alloc = mathRound(m.FixedBalanceUSD, 2)
		} else {
			alloc = mathRound(poolUSD*(m.SharePercent/100.0), 2)
		}
		exhausted := alloc <= 0
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_members (
				plan_id, user_id, share_percent, fixed_balance_usd, allocated_usd, used_usd, cycle_key, exhausted, updated_at
			) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)
		`, planID, m.UserID, m.SharePercent, m.FixedBalanceUSD, alloc, cycleKey, exhausted, nowStr); err != nil {
			a.runtime().UsageMu.Unlock()
			return PlanRow{}, err
		}
	}
	a.insertPlanLogTx(ctx, tx, planID, rec.Name, 0, "", "plan_created", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("创建计划（%d 位成员）", len(members)), nowStr)
	if err := tx.Commit(); err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed = true
	a.runtime().UsageMu.Unlock()

	a.bumpRouterRulesAndPushAsync(ctx)
	return a.getPlanRow(ctx, planID)
}

func (a *App) updatePlan(ctx context.Context, planID int, payload planSavePayload) (PlanRow, error) {
	a.runtime().UsageMu.Lock()
	existing, err := scanPlanRecord(a.db.QueryRowContext(ctx, `SELECT `+planSelectColumns+` FROM plans WHERE id = ?`, planID))
	if errors.Is(err, sql.ErrNoRows) {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, notFoundError("计划不存在")
	}
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}

	rec, members, err := a.validateAndNormalizePlanPayload(ctx, planID, payload)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	rec.CreatedAt = existing.CreatedAt
	rec.CurrentCycleKey = existing.CurrentCycleKey
	rec.CurrentCycleStartAt = existing.CurrentCycleStartAt
	rec.CurrentCycleEndAt = existing.CurrentCycleEndAt
	if rec.ResourceKey != existing.ResourceKey || rec.BudgetMode != existing.BudgetMode || rec.WindowKey != existing.WindowKey || rec.CycleMode != existing.CycleMode || rec.CycleDurationSeconds != existing.CycleDurationSeconds {
		rec.CurrentCycleKey = ""
		rec.CurrentCycleStartAt = nil
		rec.CurrentCycleEndAt = nil
	}

	now := time.Now()
	nowStr := dbTime(now)
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(rec, windowsByRes, now)
	_, poolUSD, _, _ := computePlanEffectivePool(rec, windowsByRes)

	existingMembers := map[int]planMemberRecord{}
	mRows, err := a.db.QueryContext(ctx, `
		SELECT id, user_id, allocated_usd, used_usd, cycle_key FROM plan_members WHERE plan_id = ?
	`, planID)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	for mRows.Next() {
		var m planMemberRecord
		if err := mRows.Scan(&m.ID, &m.UserID, &m.AllocatedUSD, &m.UsedUSD, &m.CycleKey); err == nil {
			existingMembers[m.UserID] = m
		}
	}
	mRows.Close()

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
		UPDATE plans
		SET name = ?, description = ?, enabled = ?,
		    resource_key = ?, resource_kind = ?, resource_provider = ?, resource_label = ?, resource_share_percent = ?,
		    budget_mode = ?, window_key = ?, baseline_usd = ?, cycle_mode = ?, cycle_duration_seconds = ?,
		    starts_at = ?, ends_at = ?, current_cycle_key = ?, current_cycle_start_at = ?, current_cycle_end_at = ?,
		    allocation_mode = ?, recalc_interval_minutes = ?, tolerance_usd = ?,
		    last_recalc_at = ?, updated_at = ?
		WHERE id = ?
	`,
		rec.Name, rec.Description, rec.Enabled,
		rec.ResourceKey, rec.ResourceKind, rec.ResourceProvider, rec.ResourceLabel, rec.ResourceSharePercent,
		rec.BudgetMode, rec.WindowKey, rec.BaselineUSD, rec.CycleMode, rec.CycleDurationSeconds,
		dbTimePtr(rec.StartsAt), dbTimePtr(rec.EndsAt), cycleKey, dbTime(cycleStart), dbTime(cycleEnd),
		rec.AllocationMode, rec.RecalcIntervalMinutes, rec.ToleranceUSD,
		nowStr, nowStr, planID,
	); err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}

	keepUserIDs := map[int]bool{}
	for _, m := range members {
		keepUserIDs[m.UserID] = true
		var alloc float64
		if rec.AllocationMode == PlanAllocationFixed {
			alloc = mathRound(m.FixedBalanceUSD, 2)
		} else {
			alloc = mathRound(poolUSD*(m.SharePercent/100.0), 2)
		}
		used := 0.0
		if old, ok := existingMembers[m.UserID]; ok {
			if old.CycleKey == cycleKey {
				used = old.UsedUSD
			}
			exhausted := alloc <= 0 || used >= alloc
			if _, err := tx.ExecContext(ctx, `
				UPDATE plan_members
				SET share_percent = ?, fixed_balance_usd = ?, allocated_usd = ?, used_usd = ?, cycle_key = ?, exhausted = ?, updated_at = ?
				WHERE id = ?
			`, m.SharePercent, m.FixedBalanceUSD, alloc, mathRound(used, 8), cycleKey, exhausted, nowStr, old.ID); err != nil {
				a.runtime().UsageMu.Unlock()
				return PlanRow{}, err
			}
		} else {
			exhausted := alloc <= 0
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO plan_members (
					plan_id, user_id, share_percent, fixed_balance_usd, allocated_usd, used_usd, cycle_key, exhausted, updated_at
				) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)
			`, planID, m.UserID, m.SharePercent, m.FixedBalanceUSD, alloc, cycleKey, exhausted, nowStr); err != nil {
				a.runtime().UsageMu.Unlock()
				return PlanRow{}, err
			}
		}
	}
	for uid, old := range existingMembers {
		if !keepUserIDs[uid] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM plan_members WHERE id = ?`, old.ID); err != nil {
				a.runtime().UsageMu.Unlock()
				return PlanRow{}, err
			}
		}
	}

	a.insertPlanLogTx(ctx, tx, planID, rec.Name, 0, "", "plan_updated", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("更新计划配置（%d 位成员）", len(members)), nowStr)
	if err := tx.Commit(); err != nil {
		a.runtime().UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed = true
	a.runtime().UsageMu.Unlock()

	a.bumpRouterRulesAndPushAsync(ctx)
	return a.getPlanRow(ctx, planID)
}

func (a *App) deletePlan(ctx context.Context, planID int) error {
	a.runtime().UsageMu.Lock()
	var name string
	err := a.db.QueryRowContext(ctx, `SELECT name FROM plans WHERE id = ?`, planID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		a.runtime().UsageMu.Unlock()
		return notFoundError("计划不存在")
	}
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.runtime().UsageMu.Unlock()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM plans WHERE id = ?`, planID); err != nil {
		_ = tx.Rollback()
		a.runtime().UsageMu.Unlock()
		return err
	}
	a.insertPlanLogTx(ctx, tx, planID, name, 0, "", "plan_deleted", nil, nil, nil, 0, 0, 0, 0, "", "删除计划", dbTime(time.Now()))
	if err := tx.Commit(); err != nil {
		a.runtime().UsageMu.Unlock()
		return err
	}
	a.runtime().UsageMu.Unlock()
	a.bumpRouterRulesAndPushAsync(ctx)
	return nil
}

func (a *App) getPlanRow(ctx context.Context, planID int) (PlanRow, error) {
	plans, membersByPlan, err := a.loadAllPlanRecords(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	now := time.Now()
	for _, p := range plans {
		if p.ID == planID {
			return buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now), nil
		}
	}
	return PlanRow{}, notFoundError("计划不存在")
}

func (a *App) handlePlans(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.adminUser(r.Context(), r); err != nil {
		return err
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/plans"), "/")
	switch path {
	case "", "state":
		switch r.Method {
		case http.MethodGet:
			state, err := a.loadPlansState(r.Context())
			if err != nil {
				return err
			}
			raw, err := json.Marshal(state)
			if err != nil {
				return err
			}
			etag := computeContentETag(raw)
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "no-cache")
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return nil
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return nil
		case http.MethodPost:
			var payload planSavePayload
			if err := decodeJSON(r, &payload); err != nil {
				return err
			}
			row, err := a.createPlan(r.Context(), payload)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusCreated, row)
			return nil
		default:
			return methodNotAllowed()
		}
	case "resources":
		if err := requireMethod(r, http.MethodGet); err != nil {
			return err
		}
		res, err := a.loadPlanResources(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, res)
		return nil
	case "recalculate":
		if err := requireMethod(r, http.MethodPost); err != nil {
			return err
		}
		if _, err := a.reconcileAllPlans(r.Context(), true, "手动触发计划重算"); err != nil {
			return err
		}
		state, err := a.loadPlansState(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, state)
		return nil
	case "router-sync":
		switch r.Method {
		case http.MethodGet:
			view, err := a.loadRouterSyncStatusView(r.Context())
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, view)
			return nil
		case http.MethodPut:
			var payload routerSyncUpdatePayload
			if err := decodeJSON(r, &payload); err != nil {
				return err
			}
			view, err := a.updateRouterSyncSettings(r.Context(), payload)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, view)
			return nil
		default:
			return methodNotAllowed()
		}
	case "router-sync/push":
		if err := requireMethod(r, http.MethodPost); err != nil {
			return err
		}
		view, err := a.pushRouterRulesNow(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, view)
		return nil
	default:
		parts := strings.Split(path, "/")
		planID, err := parseIntPath(parts[0])
		if err != nil {
			return notFoundError("Not Found")
		}
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				row, err := a.getPlanRow(r.Context(), planID)
				if err != nil {
					return err
				}
				writeJSON(w, http.StatusOK, row)
				return nil
			case http.MethodPut:
				var payload planSavePayload
				if err := decodeJSON(r, &payload); err != nil {
					return err
				}
				row, err := a.updatePlan(r.Context(), planID, payload)
				if err != nil {
					return err
				}
				writeJSON(w, http.StatusOK, row)
				return nil
			case http.MethodDelete:
				if err := a.deletePlan(r.Context(), planID); err != nil {
					return err
				}
				writeNoContent(w)
				return nil
			default:
				return methodNotAllowed()
			}
		}
		if len(parts) == 2 && parts[1] == "recalculate" {
			if err := requireMethod(r, http.MethodPost); err != nil {
				return err
			}
			a.runtime().UsageMu.Lock()
			plans, membersByPlan, err := a.loadAllPlanRecords(r.Context())
			if err != nil {
				a.runtime().UsageMu.Unlock()
				return err
			}
			windowsByRes, _, err := a.loadPoolResourceWindowsMap(r.Context())
			if err != nil {
				a.runtime().UsageMu.Unlock()
				return err
			}
			found := false
			dirty := false
			for _, p := range plans {
				if p.ID == planID {
					found = true
					_, dirty, err = a.reconcileSinglePlanLocked(r.Context(), p, membersByPlan[p.ID], windowsByRes, time.Now(), true, "手动重算单个计划")
					break
				}
			}
			a.runtime().UsageMu.Unlock()
			if err != nil {
				return err
			}
			if !found {
				return notFoundError("计划不存在")
			}
			if dirty {
				a.bumpRouterRulesAndPushAsync(r.Context())
			}
			row, err := a.getPlanRow(r.Context(), planID)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, row)
			return nil
		}
		return notFoundError("Not Found")
	}
}

func (a *App) handleCurrentUserPlans(w http.ResponseWriter, r *http.Request) error {
	user, err := a.readyUser(r.Context(), r)
	if err != nil {
		return err
	}
	if err := requireMethod(r, http.MethodGet); err != nil {
		return err
	}
	summary, err := a.currentUserPlansSummary(r.Context(), user.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, summary)
	return nil
}
