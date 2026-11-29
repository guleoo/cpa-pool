package plans

import (
	"math"
	"testing"
)

const hourMS = int64(3600 * 1000)

func capWindow(key string, resetInHours float64, period int64) PoolResourceWindow {
	return PoolResourceWindow{
		WindowKey:     key,
		PeriodSeconds: period,
		ResetAtMS:     1_000_000_000_000 + int64(resetInHours*float64(hourMS)),
	}
}

func fiveHourPlan() planRecord {
	return planRecord{
		ResourceKey:          "res",
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindow5h,
		BaselineUSD:          10,
	}
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestPlanBudgetCappedByOuterWindow(t *testing.T) {
	five := capWindow(PlanWindow5h, 4, planFiveHourPeriodSeconds)
	five.ForecastTotalUSD = 100 // budget 97 after the 3% buffer
	five.RemainingPercent = 80
	five.CurrentCostUSD = 20
	weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
	weekly.ForecastTotalUSD = 500
	weekly.ForecastRemainingUSD = 30
	windows := map[string]map[string]PoolResourceWindow{"res": {PlanWindow5h: five, PlanWindowWeekly: weekly}}

	plan := fiveHourPlan()
	plan.ResourceSharePercent = 50
	windowUSD, poolUSD, basis, _ := computePlanEffectivePool(plan, windows)
	// Spent 20 in the 5h window; the weekly window allows 30 more.
	approx(t, "windowUSD", windowUSD, 50)
	approx(t, "poolUSD", poolUSD, 25)
	if basis != "capped:weekly" {
		t.Fatalf("basis = %q, want capped:weekly", basis)
	}

	// Plenty of weekly quota left: the 5h forecast stands.
	weekly.ForecastRemainingUSD = 400
	windows["res"][PlanWindowWeekly] = weekly
	windowUSD, _, basis, _ = computePlanEffectivePool(plan, windows)
	approx(t, "windowUSD", windowUSD, 97)
	if basis != "quota" {
		t.Fatalf("basis = %q, want quota", basis)
	}
}

func TestPlanBudgetCapRules(t *testing.T) {
	plan := fiveHourPlan()
	base := func() PoolResourceWindow {
		w := capWindow(PlanWindow5h, 4, planFiveHourPeriodSeconds)
		w.ForecastTotalUSD = 100
		w.CurrentCostUSD = 5
		return w
	}

	t.Run("exhausted outer window without forecast caps at spend", func(t *testing.T) {
		weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
		weekly.RemainingPercent = 0
		windowUSD, _, basis, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), PlanWindowWeekly: weekly},
		})
		approx(t, "windowUSD", windowUSD, 5)
		if basis != "capped:weekly" {
			t.Fatalf("basis = %q", basis)
		}
	})

	t.Run("outer window without forecast or exhaustion is ignored", func(t *testing.T) {
		weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
		weekly.RemainingPercent = 40
		windowUSD, _, _, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), PlanWindowWeekly: weekly},
		})
		approx(t, "windowUSD", windowUSD, 97)
	})

	t.Run("window resetting before the bound window is ignored", func(t *testing.T) {
		// A daily window that resets in 1h refills within this 5h window.
		daily := capWindow(PlanWindowDaily, 1, planDailyPeriodSeconds)
		daily.ForecastTotalUSD = 50
		daily.ForecastRemainingUSD = 1
		windowUSD, _, _, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), PlanWindowDaily: daily},
		})
		approx(t, "windowUSD", windowUSD, 97)
	})

	t.Run("model-scoped outer window does not cap an all-model window", func(t *testing.T) {
		scoped := capWindow("weekly_opus", 72, planWeeklyPeriodSeconds)
		scoped.ModelScopeJSON = `{"kind":"models","models":["claude-opus"]}`
		scoped.ForecastTotalUSD = 50
		scoped.ForecastRemainingUSD = 1
		windowUSD, _, _, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), "weekly_opus": scoped},
		})
		approx(t, "windowUSD", windowUSD, 97)
	})

	t.Run("same model scope caps", func(t *testing.T) {
		scope := `{"kind":"models","models":["claude-opus"]}`
		bound := base()
		bound.WindowKey = "5h_opus"
		bound.ModelScopeJSON = scope
		outer := capWindow("weekly_opus", 72, planWeeklyPeriodSeconds)
		outer.ModelScopeJSON = scope
		outer.ForecastTotalUSD = 50
		outer.ForecastRemainingUSD = 2
		p := plan
		p.WindowKey = "5h_opus"
		windowUSD, _, basis, _ := computePlanEffectivePool(p, map[string]map[string]PoolResourceWindow{
			"res": {"5h_opus": bound, "weekly_opus": outer},
		})
		approx(t, "windowUSD", windowUSD, 7)
		if basis != "capped:weekly_opus" {
			t.Fatalf("basis = %q", basis)
		}
	})

	t.Run("tightest of several outer windows wins", func(t *testing.T) {
		weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
		weekly.ForecastTotalUSD = 500
		weekly.ForecastRemainingUSD = 40
		monthly := capWindow(PlanWindowMonthly, 400, 0)
		monthly.ForecastTotalUSD = 2000
		monthly.ForecastRemainingUSD = 10
		windowUSD, _, basis, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), PlanWindowWeekly: weekly, PlanWindowMonthly: monthly},
		})
		approx(t, "windowUSD", windowUSD, 15)
		if basis != "capped:monthly" {
			t.Fatalf("basis = %q", basis)
		}
	})

	t.Run("baseline fallback is capped too", func(t *testing.T) {
		bound := base()
		bound.ForecastTotalUSD = 0 // no forecast yet: baseline 10
		bound.CurrentCostUSD = 1
		weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
		weekly.ForecastTotalUSD = 500
		weekly.ForecastRemainingUSD = 3
		windowUSD, _, basis, _ := computePlanEffectivePool(plan, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: bound, PlanWindowWeekly: weekly},
		})
		approx(t, "windowUSD", windowUSD, 4)
		if basis != "capped:weekly" {
			t.Fatalf("basis = %q", basis)
		}
	})

	t.Run("fixed budget plans are not capped", func(t *testing.T) {
		p := plan
		p.BudgetMode = PlanBudgetFixed
		p.BaselineUSD = 100
		weekly := capWindow(PlanWindowWeekly, 72, planWeeklyPeriodSeconds)
		weekly.RemainingPercent = 0
		windowUSD, _, basis, _ := computePlanEffectivePool(p, map[string]map[string]PoolResourceWindow{
			"res": {PlanWindow5h: base(), PlanWindowWeekly: weekly},
		})
		approx(t, "windowUSD", windowUSD, 100)
		if basis != "fixed_budget" {
			t.Fatalf("basis = %q", basis)
		}
	})
}
