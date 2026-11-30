package pool_test

import (
	"math"
	"math/rand"
	"sort"
	"testing"

	"cpa-pool/backend/internal/pool"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestWindowForecastOriginEstimateIsUnbiased(t *testing.T) {
	// K = $50: $5.25 spent is 10.5% used, reported as 10.
	s, fc := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 5.25, 10, true)
	if fc.Status != pool.ForecastStatusReady || !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("forecast = %+v, want ready capacity 50", fc)
	}
	// remaining = 50 * (1 - 10.5%) - 3% buffer = 43.25
	if !near(fc.RemainingUSD, 43.25, 0.01) {
		t.Fatalf("remaining = %.4f, want 43.25", fc.RemainingUSD)
	}
	if !s.OriginOK {
		t.Fatal("origin hypothesis should still hold")
	}
}

func TestWindowForecastNoEstimateBelowMinimumUsedPercent(t *testing.T) {
	_, fc := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 1.0, 2, true)
	if fc.Status != pool.ForecastStatusNone || fc.CapacityUSD != 0 {
		t.Fatalf("forecast = %+v, want no estimate below %.0f%%", fc, pool.ForecastMinUsedPercent)
	}
}

func TestWindowForecastMissingRecordsSwitchToSegmentDifference(t *testing.T) {
	// K = $50, $10 (20%) was used before the pool took over and is never seen locally.
	s, _ := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 2, 24, true) // true 24%
	s, fc := pool.ObserveWindowForecast(s, 6, 32, false)                           // true 32%
	if s.OriginOK {
		t.Fatal("missing records must contradict the origin hypothesis")
	}
	if fc.Status != pool.ForecastStatusReady || !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("forecast = %+v, want capacity 50 from the segment difference", fc)
	}
}

func TestWindowForecastPolicyResetWarmsUpWithFrozenCapacity(t *testing.T) {
	s, fc := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	if !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("before reset: %+v", fc)
	}
	// Provider resets usage to 0% mid-cycle (same reset time); $1 spent since → 2%.
	s, fc = pool.ObserveWindowForecast(s, 11.25, 2, false)
	if fc.Status != pool.ForecastStatusWarmup || !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("after reset: %+v, want warmup keeping capacity 50", fc)
	}
	// $3 more → 8% since the reset; segment span 6 points → fresh estimate.
	_, fc = pool.ObserveWindowForecast(s, 14.25, 8, false)
	if fc.Status != pool.ForecastStatusReady || !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("after warm-up: %+v, want ready capacity 50", fc)
	}
}

func TestWindowForecastNewCycleDropsPreviousCapacity(t *testing.T) {
	s, _ := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	_, fc := pool.ObserveWindowForecast(s, 0, 0, true)
	if fc.Status != pool.ForecastStatusNone || fc.CapacityUSD != 0 {
		t.Fatalf("new cycle: %+v, previous capacity must not carry over", fc)
	}
}

func TestWindowForecastSaturatedKeepsCapacityWithNothingRemaining(t *testing.T) {
	s, _ := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	_, fc := pool.ObserveWindowForecast(s, 51, 100, false)
	if fc.RemainingUSD != 0 || !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("saturated: %+v", fc)
	}
}

func TestWindowForecastExhaustedWindowWithCreditsDoesNotGrow(t *testing.T) {
	// Extra credits keep the credential usable at 0% remaining, so local cost
	// keeps rising while the provider reports 100% used.
	s, _ := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	for _, cost := range []float64{51, 70, 120, 400} {
		var fc pool.WindowForecast
		s, fc = pool.ObserveWindowForecast(s, cost, 100, false)
		if fc.RemainingUSD != 0 || !near(fc.CapacityUSD, 50, 0.01) {
			t.Fatalf("cost %.0f at 100%%: %+v, want capacity frozen at 50", cost, fc)
		}
	}
}

func TestWindowForecastDecimalPercentUsesFinerStep(t *testing.T) {
	// 12.5% reported with 0.1 resolution: midpoint 12.55.
	_, fc := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 6.25, 12.5, true)
	if !near(fc.CapacityUSD, 100*6.25/12.55, 0.01) {
		t.Fatalf("decimal capacity = %.4f", fc.CapacityUSD)
	}
}

func TestPercentStepAndCycleTolerance(t *testing.T) {
	for _, tc := range []struct{ p, want float64 }{{40, 1}, {23.5, 0.1}, {16.67, 0.01}, {0, 1}} {
		if got := pool.PercentStep(tc.p); !near(got, tc.want, 1e-12) {
			t.Fatalf("PercentStep(%v) = %v, want %v", tc.p, got, tc.want)
		}
	}
	reset := int64(1_800_000_000_000)
	period := int64(5 * 3600)
	if !pool.SameForecastCycle(reset, reset+10_000, period) {
		t.Fatal("10s jitter must stay in the same cycle")
	}
	if pool.SameForecastCycle(reset, reset+period*1000, period) {
		t.Fatal("a full period later must be a new cycle")
	}
}

// TestWindowForecastSimulation replays the scenarios of the design simulation
// (5h window, $50 capacity, whole-number percents every 10 minutes) and checks
// that the estimator never over-allocates systematically.
func TestWindowForecastSimulation(t *testing.T) {
	type stats struct{ bias, overRate float64 }
	const (
		horizon  = 5 * 3600.0
		obsEvery = 600.0
		seeds    = 150
	)
	run := func(scenario string, seed int64) []float64 {
		r := rand.New(rand.NewSource(seed))
		type ev struct {
			kind string
			t    float64
			v    float64
		}
		var evs []ev
		for t := 0.0; t < horizon; {
			rate := 40.0
			if scenario == "reset_fast" && t >= 3600 && t < 5400 {
				rate = 10
			}
			t += r.ExpFloat64() * rate
			evs = append(evs, ev{"req", t, math.Exp(math.Log(0.05) + 0.8*r.NormFloat64())})
		}
		if scenario == "spread" {
			for i := 0; i < 100; i++ {
				evs = append(evs, ev{"ext", r.Float64() * horizon, 0.1})
			}
		}
		resetAt := 7200.0
		if scenario == "reset_fast" {
			resetAt = 3600
		}
		switch scenario {
		case "reset_same", "reset_new", "reset_part", "reset_cut", "reset_fast":
			evs = append(evs, ev{"reset", resetAt, 0})
		}
		switch scenario {
		case "cut", "reset_cut":
			evs = append(evs, ev{"cap", 7200, 35})
		case "raise":
			evs = append(evs, ev{"cap", 7200, 75})
		}
		for t := obsEvery; t < horizon; t += obsEvery {
			evs = append(evs, ev{"obs", t, 0})
		}
		sort.SliceStable(evs, func(i, j int) bool {
			if evs[i].t != evs[j].t {
				return evs[i].t < evs[j].t
			}
			return evs[i].kind == "obs"
		})

		K, used, cost := 50.0, 0.0, 0.0
		if scenario == "missing" {
			used = 10
		}
		state := pool.NewWindowForecastState()
		first, newCycle := true, false
		var remaining float64
		haveForecast, eventSeen, eventPending := false, false, false
		var errs []float64
		for _, e := range evs {
			switch e.kind {
			case "cap":
				K = e.v
				eventPending = true
				continue
			case "reset":
				eventPending = true
				if scenario == "reset_part" {
					used *= 0.5
				} else {
					used = 0
				}
				if scenario == "reset_new" {
					cost, newCycle = 0, true
				}
				continue
			case "obs":
				p := math.Min(100, math.Floor(100*used/K))
				var fc pool.WindowForecast
				state, fc = pool.ObserveWindowForecast(state, cost, p, first || newCycle)
				first, newCycle = false, false
				haveForecast = fc.Status == pool.ForecastStatusReady || fc.Status == pool.ForecastStatusWarmup
				remaining = fc.RemainingUSD
				if fc.Status == pool.ForecastStatusWarmup {
					haveForecast = false // budgets are frozen, not handed out from this value
				}
				if eventPending {
					eventSeen = true
				}
				continue
			}
			used += e.v
			if e.kind == "req" {
				cost += e.v
				remaining = math.Max(0, remaining-e.v)
			}
			if used >= K {
				break
			}
			if !haveForecast || (eventPending && !eventSeen) {
				continue // the gap before an event is observed is unknowable
			}
			errs = append(errs, (remaining-(K-used))/K*100)
		}
		return errs
	}
	for _, scenario := range []string{"none", "missing", "cut", "raise", "spread", "reset_same", "reset_new", "reset_part", "reset_cut", "reset_fast"} {
		var all []float64
		for seed := int64(0); seed < seeds; seed++ {
			all = append(all, run(scenario, seed)...)
		}
		if len(all) == 0 {
			t.Fatalf("%s: no samples", scenario)
		}
		var st stats
		over := 0
		for _, e := range all {
			st.bias += e
			if e > 2 {
				over++
			}
		}
		st.bias /= float64(len(all))
		st.overRate = float64(over) / float64(len(all)) * 100
		t.Logf("%-11s bias %+5.1f%%  over>2%% %4.1f%%  samples %d", scenario, st.bias, st.overRate, len(all))
		if st.bias > 0.5 {
			t.Errorf("%s: mean error %+.2f%% of capacity, want no over-allocation bias", scenario, st.bias)
		}
		if st.overRate > 8 {
			t.Errorf("%s: over-allocates by >2%% of capacity %.1f%% of the time, want <= 8%%", scenario, st.overRate)
		}
	}
}
