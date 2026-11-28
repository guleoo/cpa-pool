package inspection

import (
	"math"
	"testing"
)

func TestInspectionSchedulerDynamicIntervalAndPeakDecay(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	s := newInspectionSchedule()
	now := float64(1_700_000_000)

	// Idle first sample without prior activity -> backs off to max interval (600s).
	if err := s.Sample(now, 50, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, 0); err != nil {
		t.Fatal(err)
	}
	if got := s.Due - now; math.Abs(got-600) > 0.01 {
		t.Fatalf("idle interval = %.2f, want 600", got)
	}

	// Activity arrives at now+30 -> wakes up quickly (min interval).
	tAct := now + 30
	if err := s.Activity(tAct, lim); err != nil {
		t.Fatal(err)
	}
	if s.Due > tAct+30.01 {
		t.Fatalf("resumed activity due = %.2f, want <= %.2f", s.Due, tAct+30)
	}

	// Sample 2 at now+60: 5h dropped 10% (50 -> 40) over 60s => rate = 1/6 %/s (10 %/min), gap = 35%.
	// alpha = 0.25 + 0.5*1 = 0.75 => 0.75 * 35 / (10/60) = 157.5s, well below 600s.
	t2 := now + 60
	if err := s.Sample(t2, 40, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	iv, err := s.PredictedInterval(t2, lim)
	if err != nil {
		t.Fatal(err)
	}
	if iv < 30 || iv >= 600 {
		t.Fatalf("active predicted interval = %.2f, want in [30, 600)", iv)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("expected positive five-hour peak rate, got %.6f", s.FivePeak)
	}

	// Verify 600s half-life peak decay when consumption slows down.
	peakBefore := s.FivePeak
	t3 := t2 + 600
	if err := s.Sample(t3, 40, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.FivePeak-peakBefore*0.5) > 0.001 {
		t.Fatalf("peak decay after 600s = %.6f, want ~%.6f", s.FivePeak, peakBefore*0.5)
	}

	// Verify disabled credential schedules at reset_at and caps stale-reset retries at 2.
	resetAt := int64(t3) + 120
	if err := s.Sample(t3, 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt)) > 0.01 {
		t.Fatalf("disabled due = %.2f, want reset_at %d", s.Due, resetAt)
	}
	// Retry 1 (staleResetObservations = 1) -> min_interval (30s)
	if err := s.Sample(float64(resetAt), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+30)) > 0.01 {
		t.Fatalf("stale retry 1 due = %.2f, want %d", s.Due, resetAt+30)
	}
	// Retry 2 (staleResetObservations = 2) -> min_interval (30s)
	if err := s.Sample(float64(resetAt+30), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+60)) > 0.01 {
		t.Fatalf("stale retry 2 due = %.2f, want %d", s.Due, resetAt+60)
	}
	// Retry 3 (staleResetObservations = 3) -> falls back to max_interval (600s)
	if err := s.Sample(float64(resetAt+60), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+660)) > 0.01 {
		t.Fatalf("stale retry fallback due = %.2f, want %d", s.Due, resetAt+660)
	}
}

func TestInspectionSchedulerResetJitterPreservesBurnRate(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	s := newInspectionSchedule()
	now := float64(1_700_000_000)
	baseFiveReset := int64(now) + 18000
	baseWeekReset := int64(now) + 604800

	// Initial sample: 32% remaining, threshold 10%.
	if err := s.Sample(now, 32, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}

	// 10 minutes later: quota drops 32% -> 13% (~1.9%/min), while upstream reset_at jitters by +1s (and week by -1s).
	t1 := now + 600
	if err := s.Sample(t1, 13, 78, baseFiveReset+1, baseWeekReset-1, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("five_peak was cleared on +1s reset jitter: got %.6f", s.FivePeak)
	}
	if s.five.consumedAt != t1 {
		t.Fatalf("five consumedAt = %.2f, want %.2f", s.five.consumedAt, t1)
	}
	iv1 := s.Due - t1
	if iv1 >= 120 {
		t.Fatalf("next interval after 32%%->13%% with +1s jitter = %.2fs, want significantly shortened (<120s)", iv1)
	}

	// Follow-up sample: integer reading temporarily unchanged at 13%, reset jitters by -30s (at tolerance edge).
	// Peak must decay smoothly (not zero) and consumedAt evidence must remain preserved.
	t2 := t1 + 30
	if err := s.Sample(t2, 13, 78, baseFiveReset+1-30, baseWeekReset-1+30, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("five_peak was cleared on -30s jitter at tolerance edge")
	}
	if s.five.consumedAt != t1 {
		t.Fatalf("five consumedAt cleared on flat reading with jitter: got %.2f, want %.2f", s.five.consumedAt, t1)
	}
	if iv2 := s.Due - t2; iv2 >= 120 {
		t.Fatalf("next interval after flat reading with jitter = %.2fs, want <120s", iv2)
	}
}

func TestInspectionSchedulerResetChangeBeyondToleranceOrUnknownResetsRate(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	now := float64(1_700_000_000)
	baseFiveReset := int64(now) + 18000
	baseWeekReset := int64(now) + 604800

	for _, tc := range []struct {
		name      string
		nextReset int64
	}{
		{name: "jump_plus_31s", nextReset: baseFiveReset + 31},
		{name: "real_window_rollover", nextReset: baseFiveReset + 18000},
		{name: "unknown_zero", nextReset: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newInspectionSchedule()
			if err := s.Sample(now, 32, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			// Establish active burn rate first.
			t1 := now + 600
			if err := s.Sample(t1, 13, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			if s.FivePeak <= 0 {
				t.Fatalf("expected positive five_peak before reset change")
			}

			// Reset jumps beyond tolerance or becomes unknown (0) -> must clear peak & fall back to max interval.
			t2 := t1 + 60
			if err := s.Sample(t2, 13, 80, tc.nextReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			if s.FivePeak != 0 {
				t.Fatalf("five_peak = %.6f, want 0 after %s", s.FivePeak, tc.name)
			}
			if s.five.consumedAt != -1 {
				t.Fatalf("five consumedAt = %.2f, want -1 after %s", s.five.consumedAt, tc.name)
			}
			if got := s.Due - t2; math.Abs(got-lim.Maximum) > 0.01 {
				t.Fatalf("due interval = %.2f, want %.2f after %s", got, lim.Maximum, tc.name)
			}
		})
	}
}

