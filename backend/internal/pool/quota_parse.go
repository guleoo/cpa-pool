package pool

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var quotaWindowDurationRe = regexp.MustCompile(`^(\d+)\s*(m|h|d|w)$`)

// parseGenericQuotaWindows recursively extracts standardized ObservedWindow items
// from arbitrary provider quota JSON payloads without inventing missing cycle data.
func parseGenericQuotaWindows(body []byte) []ObservedWindow {
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil || decoded == nil {
		return nil
	}
	var out []ObservedWindow
	collectGenericQuotaWindows(decoded, "", nil, &out)
	return out
}

func collectGenericQuotaWindows(value any, path string, inheritedScope map[string]any, out *[]ObservedWindow) {
	switch v := value.(type) {
	case map[string]any:
		scope := inheritedScope
		if feature := mapText(v, "metered_feature", "meteredFeature", "limit_name", "limitName"); feature != "" {
			normalized := strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(strings.ToLower(feature))
			if normalized == "spark" || normalized == "codex_spark" || normalized == "gpt_5_3_codex_spark" {
				scope = map[string]any{"kind": "codex_spark", "complete": true}
			} else {
				scope = map[string]any{"kind": "feature", "key": feature, "complete": false}
			}
		}

		// Explicit daily/weekly percent fields (e.g. Devin / Codeium SeatManagementService).
		for _, period := range []string{"daily", "weekly"} {
			if percent, ok := mapFloat(v[period+"QuotaRemainingPercent"]); ok {
				rem := clampPercent(percent)
				dur := int64(DailyPeriodSeconds)
				wKey := WindowDaily
				if period == "weekly" {
					dur = WeeklyPeriodSeconds
					wKey = WindowWeekly
				}
				resetMS := parseTimeMS(v[period+"QuotaResetAtUnix"])
				cycleStart := int64(0)
				if resetMS > 0 {
					cycleStart = resetMS - dur*1000
				}
				winID := period
				if path != "" {
					winID = path + " / " + period
				}
				*out = append(*out, ObservedWindow{
					WindowKey:        wKey,
					WindowLabel:      period,
					ProviderWindowID: winID,
					ModelScope:       cloneScopeMap(scope),
					RemainingPercent: RoundUSD(rem, 4),
					UsedPercent:      RoundUSD(100-rem, 4),
					PeriodSeconds:    dur,
					CycleStartMS:     cycleStart,
					CycleEndMS:       resetMS,
					ResetAtMS:        resetMS,
					Raw:              v,
				})
			}
		}

		remaining, hasRemaining := mapFloat(v["remaining_fraction"])
		if !hasRemaining {
			remaining, hasRemaining = mapFloat(v["remainingFraction"])
		}
		if limit, ok := mapFloat(v["limit"]); ok && limit > 0 {
			if rem, ok := mapFloat(v["remaining"]); ok {
				remaining = rem / limit
				hasRemaining = true
			} else if usedVal, ok := mapFloat(v["used"]); ok {
				remaining = 1 - usedVal/limit
				hasRemaining = true
			}
		}
		used, hasUsed := mapFloat(v["used_percent"])
		if !hasUsed {
			used, hasUsed = mapFloat(v["creditUsagePercent"])
		}
		if !hasUsed {
			used, hasUsed = mapFloat(v["credit_usage_percent"])
		}
		if !hasUsed {
			if _, isLimit := v["kind"]; isLimit {
				used, hasUsed = mapFloat(v["percent"])
			}
		}
		if direct, ok := mapFloat(v["remaining_percent"]); ok {
			remaining = direct / 100
			hasRemaining = true
		}
		util, hasUtil := mapFloat(v["utilization"])
		if hasRemaining || hasUsed || hasUtil {
			percent := remaining * 100
			if hasUsed {
				percent = 100 - used
			}
			if hasUtil {
				percent = 100 - util
			}
			rem := clampPercent(percent)
			dur := genericQuotaDuration(v, path)
			label := path
			switch dur {
			case FiveHourPeriodSeconds:
				label = "five_hour"
			case DailyPeriodSeconds:
				label = "daily"
			case WeeklyPeriodSeconds:
				label = "weekly"
			}
			if label == "" {
				label = mapText(v, "name", "scope", "window", "kind")
			}
			wKey := ClassifyWindowKey(dur, label, path)
			if wKey == "" {
				wKey = "quota"
			}
			if label == "" {
				label = wKey
			}
			resetMS := parseTimeMS(firstPresent(v, "reset_at", "resets_at", "resetTime", "reset_time", "resetAt"))
			cycleStart := parseTimeMS(v["start_at"])
			cycleEnd := parseTimeMS(v["end_at"])
			if cycleEnd <= 0 {
				cycleEnd = resetMS
			}
			if cycleStart <= 0 && cycleEnd > 0 && dur > 0 {
				cycleStart = cycleEnd - dur*1000
			}
			winScope := cloneScopeMap(scope)
			if models, ok := v["models"].([]any); ok && len(models) > 0 {
				winScope = map[string]any{"kind": "models", "models": models, "complete": true}
			}
			*out = append(*out, ObservedWindow{
				WindowKey:        wKey,
				WindowLabel:      label,
				ProviderWindowID: path,
				WindowMode:       mapText(v, "window_mode", "windowMode"),
				ModelScope:       winScope,
				RemainingPercent: RoundUSD(rem, 4),
				UsedPercent:      RoundUSD(100-rem, 4),
				PeriodSeconds:    dur,
				CycleStartMS:     cycleStart,
				CycleEndMS:       cycleEnd,
				ResetAtMS:        resetMS,
				Raw:              v,
			})
		}

		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			childVal := v[k]
			// Kimi keeps duration in window while usage counters live in detail/usage.
			if childMap, ok := childVal.(map[string]any); ok && (k == "detail" || k == "usage") {
				if definition, ok := v["window"].(map[string]any); ok {
					merged := make(map[string]any, len(childMap)+5)
					for name, val := range childMap {
						merged[name] = val
					}
					for _, name := range []string{"duration", "timeUnit", "time_unit", "resetTime", "reset_at", "resets_at"} {
						if _, exists := merged[name]; !exists {
							if defVal, ok := definition[name]; ok {
								merged[name] = defVal
							}
						}
					}
					childVal = merged
				}
			}
			next := k
			if path != "" {
				next = path + " / " + k
			}
			collectGenericQuotaWindows(childVal, next, scope, out)
		}
	case []any:
		for i, x := range v {
			collectGenericQuotaWindows(x, fmt.Sprintf("%s %d", path, i+1), inheritedScope, out)
		}
	}
}

func genericQuotaDuration(v map[string]any, path string) int64 {
	for _, key := range []string{"limit_window_seconds", "limitWindowSeconds", "duration_seconds"} {
		if n, ok := mapFloat(v[key]); ok && n > 0 {
			return int64(n)
		}
	}
	if minutes, ok := mapFloat(v["window_duration_mins"]); ok && minutes > 0 {
		return int64(minutes * 60)
	}
	if duration, ok := mapFloat(v["duration"]); ok && duration > 0 {
		switch strings.ToUpper(mapText(v, "timeUnit", "time_unit")) {
		case "HOUR", "HOURS", "TIME_UNIT_HOUR":
			return int64(duration * 3600)
		case "DAY", "DAYS", "TIME_UNIT_DAY":
			return int64(duration * 86400)
		case "MINUTE", "MINUTES", "TIME_UNIT_MINUTE":
			return int64(duration * 60)
		case "SECOND", "SECONDS", "TIME_UNIT_SECOND", "":
			return int64(duration)
		}
	}
	if window, ok := v["window"].(string); ok {
		normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(window)), "_", "-")
		switch normalized {
		case "5h", "5-hour", "five-hour":
			return FiveHourPeriodSeconds
		case "24h", "daily", "day":
			return DailyPeriodSeconds
		case "7d", "weekly", "week":
			return WeeklyPeriodSeconds
		}
		if match := quotaWindowDurationRe.FindStringSubmatch(normalized); len(match) > 0 {
			amount, _ := strconv.ParseInt(match[1], 10, 64)
			unit := map[string]int64{"m": 60, "h": 3600, "d": 86400, "w": 604800}[match[2]]
			return amount * unit
		}
	}
	leaf := path
	if i := strings.LastIndex(path, " / "); i >= 0 {
		leaf = path[i+3:]
	}
	switch leaf {
	case "five_hour", "five-hour":
		return FiveHourPeriodSeconds
	case "seven_day", "seven_day_opus", "seven_day_sonnet", "seven_day_oauth_apps", "seven_day_cowork", "weekly":
		return WeeklyPeriodSeconds
	case "daily":
		return DailyPeriodSeconds
	}
	return 0
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			return v
		}
	}
	return nil
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func cloneScopeMap(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
