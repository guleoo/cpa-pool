package pool

import (
	"math"
	"strconv"
	"strings"
)

// Window capacity estimation.
//
// This is the only place a window's cycle total T is estimated. The credential
// card shows T and each plan's window budget is T × its share of the
// credential; nothing else derives a capacity of its own.
//
// The provider reports the used percent p of a quota window; locally we know the
// priced cost C of the requests routed through the pool since the window start.
// They are related by
//
//	p = Q( 100 * (C + b) / K )
//
// where K is the window's USD-per-100% slope, b is usage we never see (records
// from before the pool took over, archived records, or mid-cycle resets) and Q
// truncates p to the provider's reporting step. The estimator recovers K and
// outputs the cycle total T (in local cost terms = spent + estimated remaining):
//
//   - While every observation is consistent with b = 0 ("origin" hypothesis),
//     K = 100*C / (p + step/2) and T = K (equivalently C + K*(1 - (p+step/2)/100)).
//   - Once the origin hypothesis is contradicted (missing records, price/model
//     drift, or mid-cycle reset), K comes from the difference against the
//     current segment start, where b cancels out: K = 100*(C - C_a) / (p - p_a),
//     and T = C + K*(1 - (p + step/2)/100), guaranteeing T >= C.
//   - A falling percent (policy reset, capacity raise, rolling expiry), a falling
//     cost, or a contradiction inside the segment starts a new segment. Until the
//     new segment spans ForecastMinSpanPercent, K stays frozen while T = C + K*(1 - (p+step/2)/100)
//     (warm-up).
//   - Once exhausted (p >= 100), the last T is frozen with RemainingUSD = 0 so
//     extra credits spent past 100% never grow T.
//   - A new provider cycle clears the state completely. The previous cycle's
//     capacity is never reused: quotas can change with provider policy.
//
// The state is O(1) per window: no observation history is kept.
const (
	// ForecastMinUsedPercent is the lowest used percent for the origin estimate.
	ForecastMinUsedPercent = 3.0
	// ForecastMinSpanPercent is the lowest percent span for a segment estimate.
	ForecastMinSpanPercent = 5.0
)

const (
	ForecastStatusReady  = "ready"
	ForecastStatusWarmup = "warmup"
	ForecastStatusNone   = ""
)

// WindowForecastState is persisted per (resource, window) as JSON.
// Upper bounds use 0 to mean "unbounded" so the state stays JSON-encodable.
type WindowForecastState struct {
	OriginOK   bool    `json:"origin_ok"`
	OriginLo   float64 `json:"origin_lo,omitempty"`
	OriginHi   float64 `json:"origin_hi,omitempty"`
	HasSegment bool    `json:"has_segment,omitempty"`
	SegCost    float64 `json:"seg_cost,omitempty"`
	SegUsed    float64 `json:"seg_used,omitempty"`
	SegLo      float64 `json:"seg_lo,omitempty"`
	SegHi      float64 `json:"seg_hi,omitempty"`
	HasLast    bool    `json:"has_last,omitempty"`
	LastUsed   float64 `json:"last_used,omitempty"`
	LastCost   float64 `json:"last_cost,omitempty"`
	// CapacityUSD stores the estimated slope K (USD per 100% quota) used to
	// derive remaining quota during warm-up and subsequent observations.
	CapacityUSD float64 `json:"capacity_usd,omitempty"`
	// TotalUSD stores the last emitted local-cost cycle total T so exhaustion
	// (p >= 100) can freeze T without growing under extra credit spend.
	TotalUSD float64 `json:"total_usd,omitempty"`
	Segments int     `json:"segments,omitempty"`
}

// NewWindowForecastState is the state at the start of a provider cycle.
func NewWindowForecastState() WindowForecastState {
	return WindowForecastState{OriginOK: true}
}

// WindowForecast is the outcome of one observation.
type WindowForecast struct {
	// CapacityUSD is the estimated cycle total T (spent + remaining); 0 while unknown.
	CapacityUSD float64
	// RemainingUSD is max(0, T - C) at the observation instant. Later spend is
	// subtracted from it incrementally.
	RemainingUSD float64
	// Status is ready (fresh estimate), warmup (no fresh slope in this segment yet)
	// or none (no estimate ever in this cycle).
	Status string
}

// PercentStep infers the provider's reporting resolution from a reported value:
// whole numbers are treated as 1-point steps, decimals by their digit count.
func PercentStep(p float64) float64 {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return 1
	}
	if math.Abs(p-math.Round(p)) < 1e-9 {
		return 1
	}
	text := strconv.FormatFloat(p, 'f', -1, 64)
	dot := strings.IndexByte(text, '.')
	if dot < 0 {
		return 1
	}
	digits := len(text) - dot - 1
	if digits > 4 {
		digits = 4
	}
	return math.Pow10(-digits)
}

func clampUsedPercent(p float64) float64 {
	if math.IsNaN(p) || p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func validUSD(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func remainingFraction(p, step float64) float64 {
	frac := 1 - (p+step/2)/100
	if frac < 0 {
		return 0
	}
	return frac
}

func (s *WindowForecastState) startSegment(cost, used float64) {
	s.HasSegment = true
	s.SegCost, s.SegUsed = cost, used
	s.SegLo, s.SegHi = 0, 0
	s.Segments++
}

// ObserveWindowForecast advances the estimator with one provider observation.
// costUSD is the local cost since the window start, usedPercent the provider's
// value. newCycle clears the state (a new provider cycle was announced).
func ObserveWindowForecast(prev WindowForecastState, costUSD, usedPercent float64, newCycle bool) (WindowForecastState, WindowForecast) {
	s := prev
	if newCycle {
		s = NewWindowForecastState()
	}
	if math.IsNaN(costUSD) || math.IsInf(costUSD, 0) || costUSD < 0 {
		costUSD = 0
	}
	p := clampUsedPercent(usedPercent)
	step := PercentStep(p)

	if p >= 100 {
		// Saturated readings carry no capacity information: freeze the last T.
		s.HasLast, s.LastUsed, s.LastCost = true, p, costUSD
		total := s.TotalUSD
		if total <= 0 {
			total = s.CapacityUSD
		}
		if !validUSD(total) {
			return s, WindowForecast{Status: ForecastStatusNone}
		}
		s.TotalUSD = RoundUSD(total, 4)
		return s, WindowForecast{CapacityUSD: s.TotalUSD, RemainingUSD: 0, Status: ForecastStatusReady}
	}

	switch {
	case s.HasLast && (p < s.LastUsed-1e-9 || costUSD < s.LastCost-1e-9):
		// Percent fell (reset / capacity raise / rolling expiry) or local cost fell
		// (records archived): the origin no longer explains the data.
		s.OriginOK = false
		s.startSegment(costUSD, p)
	case !s.HasSegment:
		s.startSegment(costUSD, p)
	default:
		d, dp := costUSD-s.SegCost, p-s.SegUsed
		if d > 0 {
			s.SegLo = math.Max(s.SegLo, 100*d/(dp+step))
			if dp > step {
				hi := 100 * d / (dp - step)
				if s.SegHi == 0 || hi < s.SegHi {
					s.SegHi = hi
				}
			}
		}
		if s.SegHi > 0 && s.SegLo > s.SegHi {
			// Contradiction: unseen reset, capacity change or outside burst.
			s.OriginOK = false
			s.startSegment(costUSD, p)
		}
	}

	if s.OriginOK && costUSD > 0 {
		s.OriginLo = math.Max(s.OriginLo, 100*costUSD/(p+step))
		if p > 0 {
			hi := 100 * costUSD / p
			if s.OriginHi == 0 || hi < s.OriginHi {
				s.OriginHi = hi
			}
		}
		if s.OriginHi > 0 && s.OriginLo > s.OriginHi {
			s.OriginOK = false
		}
	}

	slope := 0.0
	originEstimate := false
	if s.OriginOK && p >= ForecastMinUsedPercent && costUSD > 0 {
		slope = 100 * costUSD / (p + step/2)
		originEstimate = true
	} else if span := p - s.SegUsed; s.HasSegment && span >= ForecastMinSpanPercent && costUSD-s.SegCost > 0 {
		slope = 100 * (costUSD - s.SegCost) / span
	}
	if !validUSD(slope) {
		slope = 0
	}
	s.HasLast, s.LastUsed, s.LastCost = true, p, costUSD

	if slope > 0 {
		s.CapacityUSD = RoundUSD(slope, 4)
		var total float64
		if originEstimate {
			total = slope
		} else {
			total = costUSD + slope*remainingFraction(p, step)
		}
		s.TotalUSD = RoundUSD(total, 4)
		remaining := RoundUSD(math.Max(0, total-costUSD), 4)
		return s, WindowForecast{CapacityUSD: s.TotalUSD, RemainingUSD: remaining, Status: ForecastStatusReady}
	}

	// Warm-up: reuse the last known slope K to estimate remaining quota, and
	// express T = C + K*(1 - (p+step/2)/100) so T >= C.
	if validUSD(s.CapacityUSD) {
		total := costUSD + s.CapacityUSD*remainingFraction(p, step)
		s.TotalUSD = RoundUSD(total, 4)
		remaining := RoundUSD(math.Max(0, total-costUSD), 4)
		return s, WindowForecast{CapacityUSD: s.TotalUSD, RemainingUSD: remaining, Status: ForecastStatusWarmup}
	}
	return s, WindowForecast{Status: ForecastStatusNone}
}

// SameForecastCycle reports whether two reset instants describe the same provider
// cycle, tolerating jitter of max(60s, 1% of the period).
func SameForecastCycle(prevResetMS, nextResetMS, periodSeconds int64) bool {
	if prevResetMS <= 0 || nextResetMS <= 0 {
		return prevResetMS == nextResetMS
	}
	tol := int64(60_000)
	if p := periodSeconds * 10; p > tol { // 1% of the period, in ms
		tol = p
	}
	diff := prevResetMS - nextResetMS
	if diff < 0 {
		diff = -diff
	}
	return diff <= tol
}
