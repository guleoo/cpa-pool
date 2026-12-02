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
		t.Fatalf("forecast = %+v, want ready total T = 50", fc)
	}
	// remaining = T - C = 50 - 5.25 = 44.75 (no safety buffer)
	if !near(fc.RemainingUSD, 44.75, 0.01) {
		t.Fatalf("remaining = %.4f, want 44.75", fc.RemainingUSD)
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
	// Slope K_seg = 100*(6-2)/(32-24) = 50; remaining = 50*(1-32.5%) = 33.75;
	// local cycle total T = C + remaining = 6 + 33.75 = 39.75.
	if fc.Status != pool.ForecastStatusReady || !near(s.CapacityUSD, 50, 0.01) {
		t.Fatalf("state slope = %.4f, forecast = %+v, want slope 50", s.CapacityUSD, fc)
	}
	if !near(fc.RemainingUSD, 33.75, 0.01) || !near(fc.CapacityUSD, 39.75, 0.01) {
		t.Fatalf("forecast = %+v, want T=39.75 remaining=33.75", fc)
	}
}

func TestWindowForecastSegmentTotalAlwaysAtLeastSpentNovixRegression(t *testing.T) {
	// Novix regression: weekly window at 92% used with local cost $1531.50 after
	// contradicting the origin hypothesis, with a recent segment slope K_seg ≈ 1413.7.
	// Previously returning K_seg directly gave T = 1413.7 < 1531.5; now T = C + K_seg*(1 - 92.5%) ≈ 1637.53.
	s := pool.NewWindowForecastState()
	s, _ = pool.ObserveWindowForecast(s, 400, 20, true)     // early higher slope -> K ≈ 1951
	s, _ = pool.ObserveWindowForecast(s, 1000, 50, false)   // tightens segment bounds around K ≈ 2000
	s, _ = pool.ObserveWindowForecast(s, 1418.4, 84, false) // contradicts segment -> starts new segment at (1418.4, 84%)
	// Delta = 1531.5 - 1418.4 = 113.1 over 8% span => K_seg = 100*113.1/8 = 1413.75.
	s, fc := pool.ObserveWindowForecast(s, 1531.5, 92, false)
	if s.OriginOK {
		t.Fatal("expected segment mode (OriginOK=false)")
	}
	wantK := 100 * (1531.5 - 1418.4) / 8.0 // 1413.75
	wantRem := wantK * (1 - 92.5/100)      // 106.03125
	wantT := 1531.5 + wantRem              // 1637.53125
	if fc.Status != pool.ForecastStatusReady {
		t.Fatalf("status = %q, want ready", fc.Status)
	}
	if !near(s.CapacityUSD, wantK, 0.01) {
		t.Fatalf("state slope K = %.4f, want %.4f", s.CapacityUSD, wantK)
	}
	if fc.CapacityUSD < 1531.5 {
		t.Fatalf("T = %.4f must never be less than spent 1531.5", fc.CapacityUSD)
	}
	if !near(fc.CapacityUSD, wantT, 0.01) || !near(fc.RemainingUSD, wantRem, 0.01) {
		t.Fatalf("forecast = %+v, want T=%.4f remaining=%.4f", fc, wantT, wantRem)
	}

	// Exhausting past 100% with extra credits freezes T at ~1637.53, not K_seg (1413.75) or credit spend.
	for _, cost := range []float64{1650, 1800, 2200} {
		var sat pool.WindowForecast
		s, sat = pool.ObserveWindowForecast(s, cost, 100, false)
		if sat.Status != pool.ForecastStatusReady || sat.RemainingUSD != 0 || !near(sat.CapacityUSD, wantT, 0.01) {
			t.Fatalf("exhausted at cost %.1f: %+v, want frozen T=%.4f", cost, sat, wantT)
		}
	}
}

func TestWindowForecastPolicyResetWarmsUpWithFrozenSlope(t *testing.T) {
	s, fc := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	if !near(fc.CapacityUSD, 50, 0.01) {
		t.Fatalf("before reset: %+v", fc)
	}
	// Provider resets usage to 0% mid-cycle (same reset time); $1 spent since → 2%.
	// Slope K stays frozen at 50; remaining = 50*(1-2.5%) = 48.75; T = 11.25 + 48.75 = 60.
	s, fc = pool.ObserveWindowForecast(s, 11.25, 2, false)
	if fc.Status != pool.ForecastStatusWarmup || !near(s.CapacityUSD, 50, 0.01) || !near(fc.RemainingUSD, 48.75, 0.01) || !near(fc.CapacityUSD, 60, 0.01) {
		t.Fatalf("after reset: stateK=%.2f fc=%+v, want warmup slope 50 T=60 remaining=48.75", s.CapacityUSD, fc)
	}
	// $3 more → 8% since the reset; segment span 6 points → fresh slope K=50,
	// remaining = 50*(1-8.5%) = 45.75, T = 14.25 + 45.75 = 60.
	s, fc = pool.ObserveWindowForecast(s, 14.25, 8, false)
	if fc.Status != pool.ForecastStatusReady || !near(s.CapacityUSD, 50, 0.01) || !near(fc.RemainingUSD, 45.75, 0.01) || !near(fc.CapacityUSD, 60, 0.01) {
		t.Fatalf("after warm-up: stateK=%.2f fc=%+v, want ready slope 50 T=60 remaining=45.75", s.CapacityUSD, fc)
	}
}

func TestWindowForecastNewCycleDropsPreviousCapacity(t *testing.T) {
	s, _ := pool.ObserveWindowForecast(pool.NewWindowForecastState(), 10.25, 20, true)
	_, fc := pool.ObserveWindowForecast(s, 0, 0, true)
	if fc.Status != pool.ForecastStatusNone || fc.CapacityUSD != 0 {
		t.Fatalf("new cycle: %+v, previous capacity must not carry over", fc)
	}
}

func TestWindowForecastSaturatedKeepsTotalWithNothingRemaining(t *testing.T) {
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
			t.Fatalf("cost %.0f at 100%%: %+v, want total T frozen at 50", cost, fc)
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
// that the estimator stays unbiased without a safety buffer.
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
			if e > 5 {
				over++
			}
		}
		st.bias /= float64(len(all))
		st.overRate = float64(over) / float64(len(all)) * 100
		t.Logf("%-11s bias %+5.1f%%  over>5%% %4.1f%%  samples %d", scenario, st.bias, st.overRate, len(all))
		if st.bias > 0.5 {
			t.Errorf("%s: mean error %+.2f%% of capacity, want no over-allocation bias", scenario, st.bias)
		}
		if st.overRate > 8 {
			t.Errorf("%s: over-allocates by >5%% of capacity %.1f%% of the time, want <= 8%%", scenario, st.overRate)
		}
	}
}
