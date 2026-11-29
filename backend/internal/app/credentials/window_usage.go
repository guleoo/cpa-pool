package credentials

// Helper stores request details rather than Manager's monitoring-event schema.
import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/pool"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func credentialQuotaTime(value any) int64 {
	if value == nil {
		return 0
	}
	text := credentialText(value)
	if n, err := strconv.ParseFloat(text, 64); err == nil && n > 0 {
		if n < 1e12 {
			n *= 1000
		}
		if !math.IsInf(n, 0) && !math.IsNaN(n) {
			return int64(n)
		}
	}
	if stamp, ok := core.ParseInputTime(text); ok {
		return stamp.UnixMilli()
	}
	return 0
}
func credentialQuotaDuration(v map[string]any, path string) int64 {
	for _, key := range []string{"limit_window_seconds", "limitWindowSeconds", "duration_seconds"} {
		if n, ok := v[key].(float64); ok && n > 0 {
			return int64(n)
		}
	}
	if minutes, ok := v["window_duration_mins"].(float64); ok && minutes > 0 {
		return int64(minutes * 60)
	}
	if duration, ok := v["duration"].(float64); ok && duration > 0 {
		switch strings.ToUpper(credentialFirst(v, "timeUnit", "time_unit")) {
		case "HOUR", "HOURS":
			return int64(duration * 3600)
		case "DAY", "DAYS":
			return int64(duration * 86400)
		case "MINUTE", "MINUTES":
			return int64(duration * 60)
		case "SECOND", "SECONDS", "":
			return int64(duration)
		}
	}
	if window, ok := v["window"].(string); ok {
		normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(window)), "_", "-")
		switch normalized {
		case "5h", "5-hour", "five-hour":
			return 18000
		case "24h", "daily", "day":
			return 86400
		case "7d", "weekly", "week":
			return 604800
		}
		match := regexp.MustCompile(`^(\d+)\s*(m|h|d|w)$`).FindStringSubmatch(normalized)
		if len(match) > 0 {
			amount, _ := strconv.ParseInt(match[1], 10, 64)
			return amount * map[string]int64{"m": 60, "h": 3600, "d": 86400, "w": 604800}[match[2]]
		}
	}
	// Only provider-defined named windows imply a duration. Unknown windows do not.
	leaf := path
	if i := strings.LastIndex(path, " / "); i >= 0 {
		leaf = path[i+3:]
	}
	switch leaf {
	case "five_hour", "five-hour":
		return 18000
	case "seven_day", "seven_day_opus", "seven_day_sonnet", "seven_day_oauth_apps", "seven_day_cowork", "weekly":
		return 604800
	case "daily":
		return 86400
	}
	return 0
}
func credentialQuotaMetadata(v map[string]any, path string, window map[string]any) {
	window["provider_window_id"] = path
	window["period_seconds"] = credentialQuotaDuration(v, path)
	window["reset_at"] = credentialFirst(v, "reset_at", "resets_at", "resetTime", "reset_time", "resetAt")
	if start := credentialQuotaTime(v["start_at"]); start > 0 {
		window["cycle_start_ms"] = start
	}
	if end := credentialQuotaTime(v["end_at"]); end > 0 {
		window["cycle_end_ms"] = end
	}
	if mode := credentialFirst(v, "window_mode", "windowMode"); mode != "" {
		window["window_mode"] = mode
	}
	if models, ok := v["models"].([]any); ok && len(models) > 0 {
		window["model_scope"] = map[string]any{"kind": "models", "models": models, "complete": true}
	}
}

type credentialWindowRange struct {
	From        int64    `json:"from_ms"`
	To          int64    `json:"to_ms"`
	Matched     bool     `json:"matched"`
	Requests    int      `json:"total_requests"`
	Success     int      `json:"success_calls"`
	Failure     int      `json:"failure_calls"`
	Tokens      int      `json:"total_tokens"`
	Cost        float64  `json:"total_cost"`
	SuccessRate *float64 `json:"success_rate"`
	LastSeen    *int64   `json:"last_seen_ms"`
	SyncStatus  string   `json:"sync_status"`
	ScopeStatus string   `json:"scope_match_status"`
	Unmatched   int      `json:"unmatched_requests"`
}

func credentialWindowScope(item credentialItem, path string, window map[string]any) map[string]any {
	if scope, ok := window["model_scope"].(map[string]any); ok {
		return scope
	}
	if item.Provider == "codex" || item.Provider == "openai" {
		if strings.Contains(path, "additional_rate_limits") {
			if strings.Contains(strings.ToLower(path), "spark") {
				return map[string]any{"kind": "codex_spark", "complete": true}
			}
			return map[string]any{"kind": "feature", "key": path, "complete": false}
		}
		return map[string]any{"kind": "codex_main", "complete": true}
	}
	if item.Provider == "antigravity" {
		parts := strings.Split(path, " / ")
		for i, part := range parts {
			if part == "models" && i+1 < len(parts) {
				return map[string]any{"kind": "models", "models": []any{parts[i+1]}, "complete": true}
			}
		}
		return map[string]any{"kind": "all", "complete": false}
	}
	if item.Provider == "claude" && strings.Contains(path, "seven_day_") {
		if strings.HasSuffix(path, "sonnet") {
			return map[string]any{"kind": "family", "key": "sonnet", "complete": true}
		}
		if strings.HasSuffix(path, "opus") {
			return map[string]any{"kind": "family", "key": "opus", "complete": true}
		}
		return map[string]any{"kind": "feature", "key": path, "complete": false}
	}
	return map[string]any{"kind": "all", "complete": true}
}
func credentialWindowMatches(scope map[string]any, record core.UsageRecord) (bool, bool) {
	model := ""
	if record.Model != nil {
		model = strings.ToLower(strings.TrimSpace(*record.Model))
	}
	if record.ResolvedModel != nil && strings.TrimSpace(*record.ResolvedModel) != "" {
		model = strings.ToLower(strings.TrimSpace(*record.ResolvedModel))
	} else if record.ResponseModel != nil && strings.TrimSpace(*record.ResponseModel) != "" {
		model = strings.ToLower(strings.TrimSpace(*record.ResponseModel))
	} else if record.RawJSON != "" {
		var metadata map[string]any
		_ = json.Unmarshal([]byte(record.RawJSON), &metadata)
		for _, key := range []string{"resolved_model", "resolvedModel", "analytics_model", "response_model"} {
			if value, ok := metadata[key].(string); ok && value != "" {
				model = strings.ToLower(value)
				break
			}
		}
	}
	if model == "" {
		return false, false
	}
	kind := credentialText(scope["kind"])
	switch kind {
	case "all":
		return true, true
	case "codex_main", "codex_spark":
		spark := model == "gpt-5.3-codex-spark"
		return spark == (kind == "codex_spark"), true
	case "family":
		return strings.Contains(model, credentialText(scope["key"])), true
	case "models":
		if models, ok := scope["models"].([]any); ok {
			for _, candidate := range models {
				if strings.EqualFold(model, credentialText(candidate)) {
					return true, true
				}
			}
		}
		return false, true
	default:
		return false, false
	}
}
func (s *Service) credentialWindowUsage(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) error {
	if len(windows) == 0 {
		return nil
	}
	// Source adapters expose cycle boundaries/duration; unknown/rolling windows are
	// never converted into fabricated fixed cycles.
	now := observed.UnixMilli()
	ranges := make([][2]*credentialWindowRange, len(windows))
	earliestQuery := now
	for i, window := range windows {
		path := credentialText(window["provider_window_id"])
		scope := credentialWindowScope(item, path, window)
		window["model_scope"] = scope
		window["observed_at_ms"] = now
		window["used_percent"] = 100 - window["remaining_percent"].(float64)
		seconds := int64(0)
		switch v := window["period_seconds"].(type) {
		case int64:
			seconds = v
		case float64:
			seconds = int64(v)
		}
		end := credentialQuotaTime(window["reset_at"])
		if n, ok := window["cycle_end_ms"].(int64); ok {
			end = n
		}
		duration := seconds * 1000
		mode := credentialText(window["window_mode"])
		if mode == "" {
			if duration > 0 && end > 0 {
				mode = "fixed"
			} else {
				mode = "unknown"
			}
		}
		window["window_mode"] = mode
		if duration <= 0 || duration > 366*86400000 {
			continue
		}
		start := end - duration
		if n, ok := window["cycle_start_ms"].(int64); ok && n > 0 {
			start = n
		}
		window["cycle_start_ms"] = start
		window["cycle_end_ms"] = end
		var previousFrom, previousTo, currentTo int64
		if mode == "rolling" {
			start = now - duration
			currentTo = now
			previousFrom = start - duration
			previousTo = start
		} else if (mode == "fixed" || mode == "calendar") && end > now && start < now {
			currentTo = now
			previousFrom = start - duration
			previousTo = start
		} else {
			continue
		}
		ranges[i] = [2]*credentialWindowRange{{From: start, To: currentTo, SyncStatus: "ready", ScopeStatus: "complete"}, {From: previousFrom, To: previousTo, SyncStatus: "ready", ScopeStatus: "complete"}}
		if previousFrom < earliestQuery {
			earliestQuery = previousFrom
		}
	}
	if earliestQuery == now {
		return nil
	}
	matcher := item.usageMatcher
	if matcher == nil {
		matcher = newCredentialUsageMatcher([]credentialItem{item})
	}
	// Narrow SQL to this item's observable labels, then resolve against the
	// complete inventory to reject shared/ambiguous emails and reused indexes.
	where, args := newCredentialUsageMatcher([]credentialItem{item}).detailCandidatesSQL()
	if where == "" {
		return nil
	}
	belongs := func(identity archivedCredentialIdentity) (bool, bool) {
		index, uncertain := matcher.match(identity)
		if index < 0 {
			return false, uncertain && identity.index == ""
		}
		matched := matcher.items[index]
		if item.ID != "" && matched.ID != "" {
			return item.ID == matched.ID, false
		}
		return item.Name == matched.Name && item.AuthIndex == matched.AuthIndex && credentialUsageProvider(item.Provider) == credentialUsageProvider(matched.Provider) && item.Account == matched.Account, false
	}
	if err := core.RLockUsage(ctx, &s.rt.UsageMu); err != nil {
		return err
	}
	defer s.rt.UsageMu.RUnlock()
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return err
	}
	// A retained, attributable detail is evidence of coverage. An old total
	// ledger timestamp is not: the exact window may have been archived away.
	firstRows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT CAST(timestamp AS TEXT),provider,source,source_account,auth,auth_index FROM usage_records WHERE `+where+` ORDER BY timestamp,id`, args...)
	if err != nil {
		return err
	}
	var first sql.NullString
	for firstRows.Next() {
		var stamp string
		var provider, source, account, auth, index sql.NullString
		if err := firstRows.Scan(&stamp, &provider, &source, &account, &auth, &index); err != nil {
			firstRows.Close()
			return err
		}
		identity := archivedCredentialIdentity{provider: provider.String, index: index.String, account: account.String, auth: auth.String, source: source.String}
		if matched, _ := belongs(identity); matched {
			if _, ok := core.ParseDBTime(stamp); ok {
				first = sql.NullString{String: stamp, Valid: true}
				break
			}
		}
	}
	err = firstRows.Err()
	firstRows.Close()
	if err != nil {
		return err
	}
	// A credential file can be uploaded again after this account was already in
	// use. Its creation time cannot invalidate retained, attributable details.
	firstAt, hasFirst := core.ParseDBTime(first.String)
	// Archived snapshots have no auth_index. Their absence cannot prove zero usage.
	for i, pair := range ranges {
		for _, r := range pair {
			if r == nil {
				continue
			}
			r.Matched = hasFirst && firstAt.UnixMilli() <= r.From
			scope := windows[i]["model_scope"].(map[string]any)
			if complete, _ := scope["complete"].(bool); !complete {
				r.ScopeStatus = "incomplete"
				r.Matched = false
			}
			if !r.Matched {
				r.SyncStatus = "incomplete"
			}
		}
	}
	queryArgs := append(append([]any{}, args...), core.DBTime(time.UnixMilli(earliestQuery)), core.DBTime(observed))
	rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT CAST(timestamp AS TEXT),provider,model,source,source_account,auth,auth_index,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,service_tier,resolved_model,response_model FROM usage_records WHERE `+where+` AND timestamp>=? AND timestamp<? ORDER BY timestamp,id`, queryArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r core.UsageRecord
		var stamp string
		var provider, model, source, account, auth, index, tier, resolvedModel, responseModel sql.NullString
		if err := rows.Scan(&stamp, &provider, &model, &source, &account, &auth, &index, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &tier, &resolvedModel, &responseModel); err != nil {
			return err
		}
		when, ok := core.ParseDBTime(stamp)
		if !ok {
			continue
		}
		r.Provider = core.NullableString(provider)
		r.Model = core.NullableString(model)
		r.Source = core.NullableString(source)
		if tier.Valid && strings.TrimSpace(tier.String) != "" {
			v := strings.ToLower(strings.TrimSpace(tier.String))
			r.ServiceTier = &v
		}
		r.ResolvedModel = core.NullableString(resolvedModel)
		r.ResponseModel = core.NullableString(responseModel)
		r.SourceAccount = core.NullableString(account)
		r.Auth = core.NullableString(auth)
		r.AuthIndex = core.NullableString(index)
		matched, ambiguous := belongs(observedCredentialIdentity(r))
		if !matched {
			if ambiguous {
				millis := when.UnixMilli()
				for _, pair := range ranges {
					for _, aggregate := range pair {
						if aggregate != nil && millis >= aggregate.From && millis < aggregate.To {
							aggregate.Unmatched++
							aggregate.Matched = false
							aggregate.SyncStatus = "incomplete"
							aggregate.ScopeStatus = "incomplete"
						}
					}
				}
			}
			continue
		}
		millis := when.UnixMilli()
		for i, pair := range ranges {
			scope := windows[i]["model_scope"].(map[string]any)
			matches, known := credentialWindowMatches(scope, r)
			for _, aggregate := range pair {
				if aggregate == nil || millis < aggregate.From || millis >= aggregate.To {
					continue
				}
				if !known {
					aggregate.Unmatched++
					aggregate.ScopeStatus = "incomplete"
					continue
				}
				if !matches {
					continue
				}
				aggregate.Requests++
				if r.Failed {
					aggregate.Failure++
				} else {
					aggregate.Success++
				}
				aggregate.Tokens += pricing.UsageAggregateTotalTokens(r)
				amount, unpriced := pricing.RecordCost(r, prices)
				aggregate.Cost += amount
				if unpriced {
					aggregate.ScopeStatus = "unpriced"
				}
				last := millis
				aggregate.LastSeen = &last
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for i, pair := range ranges {
		if pair[0] == nil {
			continue
		}
		for _, aggregate := range pair {
			if aggregate.Requests > 0 {
				rate := float64(aggregate.Success) / float64(aggregate.Requests)
				aggregate.SuccessRate = &rate
			}
		}
		windows[i]["current_usage"] = pair[0]
		windows[i]["previous_usage"] = pair[1]
	}
	return nil
}

// ObservedWindowUsage converts standardized pool.ObservedWindow items into UI-ready
// window maps enriched with exact current/previous cycle usage and returns per-window
// cost maps for unified pool_resource_windows forecasting.
func (s *Service) ObservedWindowUsage(ctx context.Context, item credentialItem, observedWindows []pool.ObservedWindow, observed time.Time) (map[string]float64, map[string]float64, []map[string]any, error) {
	if observed.IsZero() {
		observed = time.Now()
	}
	details := make([]map[string]any, 0, len(observedWindows))
	for _, w := range observedWindows {
		label := strings.TrimSpace(w.WindowLabel)
		if label == "" {
			label = strings.TrimSpace(w.WindowKey)
		}
		providerWinID := strings.TrimSpace(w.ProviderWindowID)
		if providerWinID == "" {
			providerWinID = label
		}
		resetAt := ""
		if w.ResetAtMS > 0 {
			resetAt = core.APIDateTime(time.UnixMilli(w.ResetAtMS))
		}
		entry := map[string]any{
			"name":               label,
			"window_key":         w.WindowKey,
			"provider_window_id": providerWinID,
			"remaining_percent":  w.RemainingPercent,
			"used_percent":       w.UsedPercent,
			"period_seconds":     w.PeriodSeconds,
			"reset_at":           resetAt,
		}
		if w.CycleStartMS > 0 {
			entry["cycle_start_ms"] = w.CycleStartMS
		}
		if w.CycleEndMS > 0 {
			entry["cycle_end_ms"] = w.CycleEndMS
		}
		if strings.TrimSpace(w.WindowMode) != "" {
			entry["window_mode"] = strings.TrimSpace(w.WindowMode)
		}
		if len(w.ModelScope) > 0 {
			entry["model_scope"] = w.ModelScope
		}
		details = append(details, entry)
	}
	if err := s.credentialWindowUsage(ctx, item, details, observed); err != nil {
		return nil, nil, nil, err
	}
	curCosts := make(map[string]float64, len(observedWindows))
	prevCosts := make(map[string]float64, len(observedWindows))
	for i, w := range observedWindows {
		wKey := strings.TrimSpace(w.WindowKey)
		if wKey == "" {
			continue
		}
		if cs, ok := details[i]["cycle_start_ms"].(int64); ok && cs > 0 && observedWindows[i].CycleStartMS <= 0 {
			observedWindows[i].CycleStartMS = cs
		}
		if ce, ok := details[i]["cycle_end_ms"].(int64); ok && ce > 0 && observedWindows[i].CycleEndMS <= 0 {
			observedWindows[i].CycleEndMS = ce
		}
		if _, exists := curCosts[wKey]; !exists {
			if cur, ok := details[i]["current_usage"].(*credentialWindowRange); ok && cur != nil {
				curCosts[wKey] = cur.Cost
			}
		}
		if _, exists := prevCosts[wKey]; !exists {
			if prev, ok := details[i]["previous_usage"].(*credentialWindowRange); ok && prev != nil {
				prevCosts[wKey] = prev.Cost
			}
		}
	}
	return curCosts, prevCosts, details, nil
}

// ObservedWindowCosts calculates current and previous cycle USD costs for a
// PoolResource's standardized ObservedWindows from retained local usage records.
func (s *Service) ObservedWindowCosts(ctx context.Context, res pool.PoolResource, observedWindows []pool.ObservedWindow, observed time.Time) (map[string]float64, map[string]float64, error) {
	if res.Kind != pool.KindCredential || len(observedWindows) == 0 {
		return nil, nil, nil
	}
	item := credentialItem{
		ID:        res.RouteCredentialID,
		Name:      res.RouteCredentialName,
		AuthIndex: res.RouteAuthIndex,
		Provider:  res.Provider,
		Account:   res.Account,
	}
	curCosts, prevCosts, _, err := s.ObservedWindowUsage(ctx, item, observedWindows, observed)
	return curCosts, prevCosts, err
}

// WindowScopeMatches reports whether a usage record counts toward a window with
// the given model scope. known is false when the record's model cannot be
// determined or the scope kind is not recognized.
func WindowScopeMatches(scope map[string]any, record core.UsageRecord) (matched, known bool) {
	return credentialWindowMatches(scope, record)
}
