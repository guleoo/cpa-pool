package inspection

import (
	"errors"
	"math"
)

// InspectionLimits defines the minimum and maximum polling intervals (in seconds)
// for the ported cpa-plugin dynamic scheduling algorithm.
type InspectionLimits struct {
	Minimum float64
	Maximum float64
}

func defaultInspectionLimits() InspectionLimits {
	return InspectionLimits{Minimum: 30, Maximum: 600}
}

func (l InspectionLimits) validate() error {
	if math.IsNaN(l.Minimum) || math.IsInf(l.Minimum, 0) ||
		math.IsNaN(l.Maximum) || math.IsInf(l.Maximum, 0) ||
		l.Minimum <= 0 || l.Maximum < l.Minimum {
		return errors.New("invalid scheduling limits")
	}
	return nil
}

type inspectionScheduleWindow struct {
	remaining              float64
	threshold              float64
	reset                  int64
	observed               bool
	consumedAt             float64
	staleResetObservations uint
}

// InspectionSchedule is a pure 1-to-1 Go port of cpa-plugin's quota_guard::Schedule.
// All time parameters are caller-supplied monotonic seconds.
// Rates are remaining-percentage points per second, tracked independently per window.
type InspectionSchedule struct {
	five            inspectionScheduleWindow
	weekly          inspectionScheduleWindow
	calls           uint64
	sampledCalls    uint64
	probeGeneration uint64
	backoffUntil    float64
	disabled        bool

	Due          float64
	LastSample   float64
	LastActivity float64
	FivePeak     float64
	WeeklyPeak   float64
}

func newInspectionSchedule() *InspectionSchedule {
	return &InspectionSchedule{
		five:         inspectionScheduleWindow{remaining: 100, threshold: 5, consumedAt: -1},
		weekly:       inspectionScheduleWindow{remaining: 100, threshold: 5, consumedAt: -1},
		LastSample:   -1,
		LastActivity: -1,
	}
}

func inspectionDecay(rate, age float64) float64 {
	return rate * math.Exp2(-math.Max(0, age)/600.0)
}

func inspectionClamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

const inspectionResetJitterSeconds int64 = 30

func sameResetWindow(previous, current int64) bool {
	if previous == current {
		return true
	}
	if previous <= 0 || current <= 0 {
		return false
	}
	if previous <= current {
		return current-previous <= inspectionResetJitterSeconds
	}
	return previous-current <= inspectionResetJitterSeconds
}

func (s *InspectionSchedule) observeWindow(w *inspectionScheduleWindow, peak *float64, remaining, threshold float64, reset int64, age, nowSec float64) {
	if !w.observed || !sameResetWindow(w.reset, reset) || remaining > w.remaining {
		*peak = 0
		w.consumedAt = -1
	} else if age > 0 {
		instant := math.Max(0, w.remaining-remaining) / age
		*peak = math.Max(instant, inspectionDecay(*peak, age))
		if remaining < w.remaining {
			w.consumedAt = nowSec
		}
	}
	w.remaining = remaining
	w.threshold = threshold
	w.reset = reset
	w.observed = true
}

func (s *InspectionSchedule) windowInterval(w inspectionScheduleWindow, peak, nowSec float64, limits InspectionLimits) float64 {
	speed := inspectionDecay(peak, nowSec-s.LastSample)
	if speed <= 1e-12 {
		return limits.Maximum
	}
	gap := math.Max(0, w.remaining-w.threshold-speed*math.Max(0, nowSec-s.LastSample))
	alpha := 0.25 + 0.5*math.Min(1.0, gap/10.0)
	return inspectionClamp(alpha*gap/speed, limits.Minimum, limits.Maximum)
}

func updateStaleReset(w *inspectionScheduleWindow, nowSec float64, disabled bool) {
	if !disabled || w.remaining > w.threshold || w.reset <= 0 || float64(w.reset) > nowSec {
		w.staleResetObservations = 0
		return
	}
	// Two short retries near an expected reset are enough. A successful but
	// stale quota response must not pin a disabled credential to fast polling.
	if w.staleResetObservations < 3 {
		w.staleResetObservations++
	}
}

func (s *InspectionSchedule) resetInterval(nowSec float64, limits InspectionLimits) float64 {
	interval := limits.Minimum
	depleted := false
	for _, w := range []*inspectionScheduleWindow{&s.five, &s.weekly} {
		if w.remaining <= w.threshold {
			depleted = true
			if w.reset <= 0 || w.staleResetObservations >= 3 {
				return limits.Maximum
			}
			interval = math.Max(interval, float64(w.reset)-nowSec)
		}
	}
	if !depleted {
		return limits.Minimum
	}
	return inspectionClamp(interval, limits.Minimum, limits.Maximum)
}

func (s *InspectionSchedule) Generation() uint64 {
	return s.calls
}

func (s *InspectionSchedule) Ready(nowSec float64) bool {
	return nowSec >= s.Due
}

func (s *InspectionSchedule) PredictedInterval(nowSec float64, limits InspectionLimits) (float64, error) {
	if err := limits.validate(); err != nil {
		return 0, err
	}
	if nowSec < s.backoffUntil {
		return inspectionClamp(s.backoffUntil-nowSec, limits.Minimum, limits.Maximum), nil
	}
	if s.disabled {
		return s.resetInterval(nowSec, limits), nil
	}
	recent := func(observedAt float64) bool {
		return observedAt >= 0 && nowSec-observedAt < limits.Maximum
	}
	if s.LastSample < 0 ||
		(!recent(s.LastActivity) && !recent(s.five.consumedAt) && !recent(s.weekly.consumedAt) && s.calls == s.sampledCalls) {
		return limits.Maximum, nil
	}
	return math.Min(
		s.windowInterval(s.five, s.FivePeak, nowSec, limits),
		s.windowInterval(s.weekly, s.WeeklyPeak, nowSec, limits),
	), nil
}

func (s *InspectionSchedule) Activity(nowSec float64, limits InspectionLimits) error {
	if err := limits.validate(); err != nil {
		return err
	}
	resumed := s.LastActivity < 0 || nowSec-s.LastActivity >= limits.Maximum
	s.calls++
	if resumed {
		s.probeGeneration = s.calls
	}
	s.LastActivity = nowSec
	if nowSec < s.backoffUntil || s.disabled {
		return nil
	}
	var delay float64
	if resumed || s.LastSample < 0 {
		delay = limits.Minimum
	} else {
		var err error
		delay, err = s.PredictedInterval(nowSec, limits)
		if err != nil {
			return err
		}
	}
	candidate := math.Max(s.LastSample+limits.Minimum, nowSec+delay)
	if s.Due <= 0 {
		s.Due = candidate
	} else {
		s.Due = math.Min(s.Due, candidate)
	}
	return nil
}

func (s *InspectionSchedule) Sample(
	nowSec float64,
	five, weekly float64,
	fiveReset, weeklyReset int64,
	disabled bool,
	fiveThreshold, weeklyThreshold float64,
	limits InspectionLimits,
	capturedGeneration uint64,
) error {
	if err := limits.validate(); err != nil {
		return err
	}
	if math.IsNaN(five) || math.IsInf(five, 0) || five < 0 || five > 100 ||
		math.IsNaN(weekly) || math.IsInf(weekly, 0) || weekly < 0 || weekly > 100 ||
		math.IsNaN(fiveThreshold) || math.IsInf(fiveThreshold, 0) || fiveThreshold < 0 || fiveThreshold > 100 ||
		math.IsNaN(weeklyThreshold) || math.IsInf(weeklyThreshold, 0) || weeklyThreshold < 0 || weeklyThreshold > 100 ||
		(s.LastSample >= 0 && nowSec < s.LastSample) {
		return errors.New("invalid sample")
	}
	if capturedGeneration > s.calls {
		capturedGeneration = s.calls
	}
	initialProbe := s.LastSample < 0 && s.calls > 0
	resumedProbe := s.probeGeneration > s.sampledCalls
	age := 0.0
	if s.LastSample >= 0 {
		age = nowSec - s.LastSample
	}
	s.observeWindow(&s.five, &s.FivePeak, five, fiveThreshold, fiveReset, age, nowSec)
	s.observeWindow(&s.weekly, &s.WeeklyPeak, weekly, weeklyThreshold, weeklyReset, age, nowSec)
	updateStaleReset(&s.five, nowSec, disabled)
	updateStaleReset(&s.weekly, nowSec, disabled)
	s.LastSample = nowSec
	s.disabled = disabled
	s.backoffUntil = 0
	s.sampledCalls = capturedGeneration
	nextInterval, err := s.PredictedInterval(nowSec, limits)
	if err != nil {
		return err
	}
	s.Due = nowSec + nextInterval
	if !s.disabled && (initialProbe || resumedProbe || s.probeGeneration > s.sampledCalls) {
		s.Due = math.Min(s.Due, nowSec+limits.Minimum)
	}
	return nil
}

func (s *InspectionSchedule) Fail(nowSec float64, limits InspectionLimits) error {
	if err := limits.validate(); err != nil {
		return err
	}
	s.backoffUntil = nowSec + limits.Maximum
	s.Due = s.backoffUntil
	return nil
}

func (s *InspectionSchedule) Reconfigure(nowSec float64, limits InspectionLimits) error {
	if err := limits.validate(); err != nil {
		return err
	}
	if s.backoffUntil > nowSec {
		s.backoffUntil = math.Min(s.backoffUntil, nowSec+limits.Maximum)
		s.Due = s.backoffUntil
	} else {
		lo := math.Max(nowSec, s.LastSample+limits.Minimum)
		s.Due = inspectionClamp(s.Due, lo, nowSec+limits.Maximum)
	}
	return nil
}
