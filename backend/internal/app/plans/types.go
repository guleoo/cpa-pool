package plans

import (
	"math"
	"time"

	"cpa-pool/backend/internal/app/core"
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
	PlanCycleNeverExpires   = "never_expires"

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
	PlanID                 string          `json:"plan_id"`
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
	Priority               int             `json:"priority"`
	AllowedModels          []string        `json:"allowed_models"`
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

type CurrentUserPlansResponse struct {
	Plans             []core.UserPlanBrief `json:"plans"`
	Logs              []PlanLogItem        `json:"logs"`
	ActivePlanCount   int                  `json:"active_plan_count"`
	EligiblePlanCount int                  `json:"eligible_plan_count"`
	TotalAllocatedUSD float64              `json:"total_allocated_usd"`
	TotalUsedUSD      float64              `json:"total_used_usd"`
	TotalRemainingUSD float64              `json:"total_remaining_usd"`
}

type planMemberInput struct {
	UserID          int     `json:"user_id"`
	SharePercent    float64 `json:"share_percent"`
	FixedBalanceUSD float64 `json:"fixed_balance_usd"`
}

type planSavePayload struct {
	PlanID                string            `json:"plan_id"`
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
	Priority              int               `json:"priority"`
	AllowedModels         []string          `json:"allowed_models"`
	Members               []planMemberInput `json:"members"`
}

type planRecord struct {
	ID                    int
	PlanID                string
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
	Priority              int
	AllowedModels         modelList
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
	if t, ok := core.ParseDBTime(raw); ok {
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
