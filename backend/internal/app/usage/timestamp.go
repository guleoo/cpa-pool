package usage

import (
	"cpa-pool/backend/internal/app/core"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// Request timestamps come from the event itself, never from nested response
// metadata. Explicit millisecond fields retain their unit, even near the epoch.
func usageTimestampValue(value any) (any, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range []string{"timestamp", "time", "created_at", "createdAt", "created", "request_time", "requestTime", "timestamp_ms", "timestampMs"} {
		if value, exists := object[key]; exists && value != nil {
			return value, key == "timestamp_ms" || key == "timestampMs"
		}
	}
	return nil, false
}

func parseUsageTimestamp(value any, milliseconds bool) (time.Time, error) {
	if value == nil {
		return time.Now().In(core.TimeLocation), nil
	}
	var text string
	switch typed := value.(type) {
	case string:
		text = strings.TrimSpace(typed)
		if parsed, ok := core.ParseInputTime(text); ok {
			return parsed, nil
		}
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return time.Time{}, errors.New("invalid usage timestamp")
		}
		text = strconv.FormatFloat(typed, 'f', -1, 64)
	case json.Number:
		text = typed.String()
	default:
		return time.Time{}, errors.New("invalid usage timestamp")
	}
	// Integer/fraction arithmetic avoids losing the milliseconds of a modern epoch.
	if strings.ContainsAny(text, "eE") {
		number, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return time.Time{}, errors.New("invalid usage timestamp")
		}
		text = strconv.FormatFloat(number, 'f', -1, 64)
	}
	whole, fraction, _ := strings.Cut(text, ".")
	number, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || number < 0 {
		return time.Time{}, errors.New("invalid usage timestamp")
	}
	if !milliseconds && number >= 10_000_000_000 {
		milliseconds = true
	}
	digits := 9
	seconds, nanos := number, int64(0)
	if milliseconds {
		seconds, nanos, digits = number/1000, number%1000*1_000_000, 6
	}
	if seconds > 253402300799 {
		return time.Time{}, errors.New("usage timestamp exceeds supported date range")
	}
	for _, char := range fraction {
		if char < '0' || char > '9' {
			return time.Time{}, errors.New("invalid usage timestamp")
		}
	}
	if len(fraction) > digits {
		fraction = fraction[:digits]
	}
	fraction += strings.Repeat("0", digits-len(fraction))
	subsecond, err := strconv.ParseInt(fraction, 10, 64)
	if err != nil {
		return time.Time{}, errors.New("invalid usage timestamp")
	}
	return time.Unix(seconds, nanos+subsecond).In(core.TimeLocation), nil
}
