package pool

import (
	"math"
	"strconv"
	"strings"
)

// Window capacity estimation.
//
// The provider reports the used percent p of a quota window; locally we know the
// priced cost C of the requests routed through the pool since the window start.
// They are related by
//
//	p = Q( 100 * (C + b) / K )
//
// where K is the window capacity in USD, b is usage we never see (records from
// before the pool took over, archived records) and Q truncates p to the
// provider's reporting step. The estimator recovers K:
//
//   - While every observation is consistent with b = 0 ("origin" hypothesis),
//     K = 100*C / (p + step/2), the widest-span and unbiased estimate.
//   - Once the origin hypothesis is contradicted (missing records), K comes from
//     the difference against the current segment start, where b cancels out:
//     K = 100*(C - C_a) / (p - p_a).
//   - A falling percent (policy reset, capacity raise, rolling expiry), a falling
//     cost, or a contradiction inside the segment starts a new segment. Until the
//     new segment spans ForecastMinSpanPercent there is no estimate (warm-up).
//   - A new provider cycle clears the state completely. The previous cycle's
//     capacity is never reused: quotas can change with provider policy.
//
// The state is O(1) per window: no observation history is kept.
const (
	// ForecastMinUsedPercent is the lowest used percent for the origin estimate.
	ForecastMinUsedPercent = 3.0
	// ForecastMinSpanPercent is the lowest percent span for a segment estimate.
	ForecastMinSpanPercent = 5.0
	// ForecastBufferFraction of the estimated capacity is never handed out.
	ForecastBufferFraction = 0.03
)

const (
	ForecastStatusReady  = "ready"
	ForecastStatusWarmup = "warmup"
	ForecastStatusNone   = ""
)

// WindowForecastState is persisted per (resource, window) as JSON.
// Upper bounds use 0 to mean "unbounded" so the state stays JSON-encodable.
type WindowForecastState struct {
	OriginOK    bool    `json:"origin_ok"`
	OriginLo    float64 `json:"origin_lo,omitempty"`
	OriginHi    float64 `json:"origin_hi,omitempty"`
	HasSegment  bool    `json:"has_segment,omitempty"`
	SegCost     float64 `json:"seg_cost,omitempty"`
	SegUsed     float64 `json:"seg_used,omitempty"`
	SegLo       float64 `json:"seg_lo,omitempty"`
	SegHi       float64 `json:"seg_hi,omitempty"`
	HasLast     bool    `json:"has_last,omitempty"`
	LastUsed    float64 `json:"last_used,omitempty"`
	LastCost    float64 `json:"last_cost,omitempty"`
	CapacityUSD float64 `json:"capacity_usd,omitempty"`
	Segments    int     `json:"segments,omitempty"`
}

// NewWindowForecastState is the state at the start of a provider cycle.
func NewWindowForecastState() WindowForecastState {
	return WindowForecastState{OriginOK: true}
}

// WindowForecast is the outcome of one observation.
type WindowForecast struct {
	// CapacityUSD is the estimated window capacity; 0 while unknown.
	CapacityUSD float64
	// RemainingUSD is what may still be handed out at the observation instant,
	// after the safety buffer. Later spend is subtracted from it incrementally.
	RemainingUSD float64
	// Status is ready (fresh estimate), warmup (no estimate in this segment yet)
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
		// Saturated readings carry no capacity information: keep the estimate.
		s.HasLast, s.LastUsed, s.LastCost = true, p, costUSD
		return s, forecastResult(s, s.CapacityUSD, 0)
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

	capacity := 0.0
	if s.OriginOK && p >= ForecastMinUsedPercent && costUSD > 0 {
		capacity = 100 * costUSD / (p + step/2)
	} else if span := p - s.SegUsed; s.HasSegment && span >= ForecastMinSpanPercent && costUSD-s.SegCost > 0 {
		capacity = 100 * (costUSD - s.SegCost) / span
	}
	if !validUSD(capacity) {
		capacity = 0
	}
	s.HasLast, s.LastUsed, s.LastCost = true, p, costUSD

	remaining := 0.0
	if capacity > 0 {
		s.CapacityUSD = RoundUSD(capacity, 4)
		remaining = capacity*(1-(p+step/2)/100) - ForecastBufferFraction*capacity
		return s, WindowForecast{CapacityUSD: s.CapacityUSD, RemainingUSD: RoundUSD(math.Max(0, remaining), 4), Status: ForecastStatusReady}
	}
	return s, forecastResult(s, 0, -1)
}

// forecastResult reports a frozen estimate: the last known capacity is kept so
// plan budgets do not move while a new segment warms up.
func forecastResult(s WindowForecastState, capacity float64, remaining float64) WindowForecast {
	if capacity <= 0 {
		capacity = s.CapacityUSD
	}
	if capacity <= 0 {
		return WindowForecast{Status: ForecastStatusNone}
	}
	if remaining < 0 {
		p := s.LastUsed
		remaining = capacity*(1-(p+PercentStep(p)/2)/100) - ForecastBufferFraction*capacity
	}
	status := ForecastStatusWarmup
	if s.LastUsed >= 100 {
		status = ForecastStatusReady
	}
	return WindowForecast{CapacityUSD: capacity, RemainingUSD: RoundUSD(math.Max(0, remaining), 4), Status: status}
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
