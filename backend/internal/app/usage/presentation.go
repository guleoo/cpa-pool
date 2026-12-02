package usage

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

var usageDiagnosticSecret = regexp.MustCompile(`(?i)(bearer\s+)[^\s,;"'<>]+|\bsk-[a-zA-Z0-9_-]+|((?:api[_-]?key|token|password|secret)\s*[=:]\s*)[^\s,;"'<>]+|(://)[^/\s@]+@|\b[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}\b`)

type usageRawMetadata struct {
	ServiceTier    string
	AuthType       string
	RequestedModel *string
	ResolvedModel  *string
	ResponseModel  *string
	FailStatusCode *int
	FailSummary    *string
}

func extractUsageRawMetadata(raw map[string]any, provider string) usageRawMetadata {
	if raw == nil {
		return usageRawMetadata{}
	}
	readStr := func(keys ...string) *string {
		for _, key := range keys {
			if value, ok := raw[key].(string); ok {
				if trimmed := strings.TrimSpace(value); trimmed != "" {
					return &trimmed
				}
			}
		}
		return nil
	}
	readLower := func(keys ...string) string {
		if v := readStr(keys...); v != nil {
			return strings.ToLower(*v)
		}
		return ""
	}
	requestTier := readLower("request_service_tier", "requestServiceTier")
	responseTier := readLower("response_service_tier", "responseServiceTier")
	serviceTier := readLower("service_tier", "serviceTier")
	identity := strings.ToLower(provider + " " + readLower("provider") + " " + readLower("executor_type", "executorType") + " " + readLower("auth_provider_snapshot", "authProviderSnapshot") + " " + readLower("auth_type", "authType"))
	order := []string{responseTier, serviceTier, requestTier}
	if strings.Contains(identity, "codex") {
		order = []string{requestTier, serviceTier, responseTier}
	}
	effectiveTier := ""
	for _, t := range order {
		if t != "" {
			effectiveTier = t
			break
		}
	}

	authType := ""
	if v := readStr("auth_type", "authType"); v != nil {
		authType = *v
	}

	var code *int
	for _, key := range []string{"fail_status_code", "failStatusCode"} {
		if n, ok := raw[key].(float64); ok && n >= 100 && n <= 599 && n == float64(int(n)) {
			v := int(n)
			code = &v
			break
		}
	}

	rawSummary := readStr("fail_summary", "failSummary")
	// CPA v8.1.4+ emits nested fail: { status_code, body, code } on every record
	// (with status_code: 200, body: "" on success). Only extract on actual failures
	// so the hot path for successful requests pays zero string/regex CPU cost.
	if (code == nil || rawSummary == nil) && raw["fail"] != nil {
		if failObj, ok := raw["fail"].(map[string]any); ok {
			isFailed, _ := raw["failed"].(bool)
			var nestedCode *int
			if n, ok := failObj["status_code"].(float64); ok && n >= 100 && n <= 599 && n == float64(int(n)) {
				v := int(n)
				nestedCode = &v
			}
			nestedBody, _ := failObj["body"].(string)
			nestedBody = strings.TrimSpace(nestedBody)
			nestedErrCode, _ := failObj["code"].(string)
			nestedErrCode = strings.TrimSpace(nestedErrCode)

			if isFailed || nestedBody != "" || nestedErrCode != "" || (nestedCode != nil && *nestedCode >= 400) {
				if code == nil && nestedCode != nil {
					code = nestedCode
				}
				if rawSummary == nil {
					if nestedBody != "" {
						rawSummary = &nestedBody
					} else if nestedErrCode != "" {
						rawSummary = &nestedErrCode
					}
				}
			}
		}
	}

	var summary *string
	if rawSummary != nil {
		sanitized := *rawSummary
		// Cap length before redaction to keep CPU bounded on large upstream error bodies.
		if len(sanitized) > 2048 {
			sanitized = sanitized[:2048]
			for len(sanitized) > 0 && (sanitized[len(sanitized)-1]&0xc0) == 0x80 {
				sanitized = sanitized[:len(sanitized)-1]
			}
		}
		for _, key := range []string{"api_key", "apiKey", "authorization", "access_token", "refresh_token", "source", "source_account", "auth_index", "authIndex"} {
			if secret, ok := raw[key].(string); ok && secret != "" {
				sanitized = strings.ReplaceAll(sanitized, secret, "[redacted]")
			}
		}
		sanitized = usageDiagnosticSecret.ReplaceAllString(sanitized, "[redacted]")
		if len(sanitized) > 2048 {
			sanitized = sanitized[:2048]
		}
		summary = &sanitized
	}

	resolvedModel := readStr("resolved_model", "resolvedModel", "analytics_model")
	return usageRawMetadata{
		ServiceTier:    effectiveTier,
		AuthType:       authType,
		RequestedModel: readStr("requested_model", "requestedModel"),
		ResolvedModel:  resolvedModel,
		ResponseModel:  readStr("response_model", "responseModel"),
		FailStatusCode: code,
		FailSummary:    summary,
	}
}

// Only explicitly supported presentation fields leave raw telemetry. Never
// expose an arbitrary nested payload in a list response.
func usagePresentationFields(record core.UsageRecord, redaction usageRedactionOptions) map[string]any {
	reqModel := record.RequestedModel
	resModel := record.ResolvedModel
	respModel := record.ResponseModel
	code := record.FailStatusCode
	summary := record.FailSummary

	// Fallback for in-memory structs constructed in unit tests with RawJSON only.
	if record.RawJSON != "" && reqModel == nil && resModel == nil && respModel == nil && code == nil && summary == nil {
		var raw map[string]any
		if json.Unmarshal([]byte(record.RawJSON), &raw) == nil && raw != nil {
			meta := extractUsageRawMetadata(raw, core.ValueOr(record.Provider, ""))
			reqModel = meta.RequestedModel
			resModel = meta.ResolvedModel
			respModel = meta.ResponseModel
			code = meta.FailStatusCode
			summary = meta.FailSummary
		}
	}

	_ = redaction
	return map[string]any{
		"requested_model":  reqModel,
		"resolved_model":   resModel,
		"response_model":   respModel,
		"fail_status_code": code,
		"fail_summary":     summary,
	}
}

// Summaries push aggregation down into SQLite using materialized scalar columns
// without touching raw_json or performing unnecessary sorting. When no raw-only
// filter (source/request_id) is active, historical snapshotted days are read
// from usage_snapshots and only uncovered live rows (snapshot_covered=0) are
// read from usage_records, matching the dashboard split.
func (s *Service) filteredUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]pricing.ModelPrice) (map[string]any, error) {
	summary, _, err := s.filteredUsageSummaryWithDetailCount(ctx, filters, prices)
	return summary, err
}

func (s *Service) filteredUsageSummaryWithDetailCount(ctx context.Context, filters UsageFilters, prices map[[2]string]pricing.ModelPrice) (map[string]any, int, error) {
	useSnapshots := filters.SourceKey == nil && filters.RequestID == nil
	responseFilters := filters
	var summary usageSummaryAccumulator
	var snapRequests, completeSnapRequests int

	if useSnapshots {
		normalized, err := s.normalizeSnapshotFilters(ctx, filters)
		if err != nil {
			return nil, 0, err
		}
		responseFilters = normalized
		snapWhere, snapArgs := snapshotWhere(normalized)
		snapRows, err := s.rt.ReadConn().QueryContext(ctx, `
			SELECT failed,
			       COALESCE(SUM(requests), 0),
			       COALESCE(SUM(CASE WHEN EXISTS(
			           SELECT 1 FROM usage_snapshot_days d
			           WHERE d.day = usage_snapshots.day AND d.details_complete = 1
			       ) THEN requests ELSE 0 END), 0),
			       COALESCE(SUM(MAX(input_tokens, 0)), 0),
			       COALESCE(SUM(MAX(output_tokens, 0)), 0),
			       COALESCE(SUM(MAX(cached_tokens, 0)), 0),
			       COALESCE(SUM(MAX(reasoning_tokens, 0)), 0),
			       COALESCE(SUM(MAX(total_tokens, 0)), 0),
			       COALESCE(SUM(cost_usd), 0),
			       COALESCE(SUM(unpriced_count), 0),
			       COALESCE(SUM(CASE WHEN ttft_sum > 0 THEN ttft_sum ELSE 0 END), 0),
			       COALESCE(SUM(CASE WHEN ttft_sum > 0 THEN ttft_count ELSE 0 END), 0)
			FROM usage_snapshots `+snapWhere+` AND requests > 0
			GROUP BY failed`, snapArgs...)
		if err != nil {
			return nil, 0, err
		}
		for snapRows.Next() {
			var failed bool
			var reqs, completeReqs, input, output, cached, reasoning, total, unpriced, ttftCount int
			var costSum, ttftSum float64
			if err := snapRows.Scan(&failed, &reqs, &completeReqs, &input, &output, &cached, &reasoning, &total, &costSum, &unpriced, &ttftSum, &ttftCount); err != nil {
				snapRows.Close()
				return nil, 0, err
			}
			snapRequests += reqs
			completeSnapRequests += completeReqs
			summary.count += reqs
			summary.snapshots += reqs
			if failed {
				summary.failed += reqs
			}
			summary.input += input
			summary.output += output
			summary.cached += cached
			summary.reasoning += reasoning
			summary.total += total
			summary.cost = core.MathRound(summary.cost+costSum, 8)
			summary.unpriced += unpriced
			summary.ttftTotal += ttftSum
			summary.ttftCount += ttftCount
		}
		if err := snapRows.Err(); err != nil {
			snapRows.Close()
			return nil, 0, err
		}
		snapRows.Close()
	}

	rawFilters := responseFilters
	if useSnapshots {
		rawFilters.UncoveredOnly = true
	}
	if err := s.accumulateRawUsageSummary(ctx, rawFilters, prices, &summary); err != nil {
		return nil, 0, err
	}

	resp := summary.response(responseFilters)
	if !useSnapshots {
		return resp, summary.count, nil
	}

	uncoveredCount := summary.count - snapRequests
	sameRange := equalTimePtr(filters.Start, responseFilters.Start) && equalTimePtr(filters.End, responseFilters.End)
	if sameRange && snapRequests == completeSnapRequests {
		return resp, summary.count, nil
	}
	if sameRange {
		canUseSplitCount, hasAnyRaw, err := s.retainedRecordsCoverOnlyCompleteSnapshots(ctx, filters)
		if err != nil {
			return nil, 0, err
		}
		if !hasAnyRaw {
			return resp, 0, nil
		}
		if canUseSplitCount {
			return resp, completeSnapRequests + uncoveredCount, nil
		}
	}
	detailTotal, err := s.countRetainedUsageRecords(ctx, filters)
	if err != nil {
		return nil, 0, err
	}
	return resp, detailTotal, nil
}

func (s *Service) accumulateRawUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]pricing.ModelPrice, summary *usageSummaryAccumulator) error {
	where, args := usageWhere(filters)
	hasLongContext := false
	for _, p := range prices {
		if p.LongContextThresholdTokens != nil {
			hasLongContext = true
			break
		}
	}

	// Fast path: SQLite GROUP BY pushdown when no source_key post-filter and no
	// model uses a per-request long-context threshold.
	if filters.SourceKey == nil && !hasLongContext {
		cutoff := pricing.UltrafastGPT62CutoffUnix
		rows, err := s.rt.ReadConn().QueryContext(ctx, `
			SELECT provider, model, service_tier, failed,
			       CASE WHEN CAST(COALESCE(strftime('%s', timestamp), '0') AS INTEGER) < ? THEN 0 ELSE 1 END,
			       COUNT(*),
			       SUM(MAX(input_tokens, 0)),
			       SUM(MAX(output_tokens, 0)),
			       SUM(MAX(cached_tokens, 0)),
			       SUM(MAX(cache_read_tokens, 0)),
			       SUM(MAX(cache_creation_tokens, 0)),
			       SUM(MAX(reasoning_tokens, 0)),
			       SUM(MAX(total_tokens, 0)),
			       SUM(CASE WHEN ttft_ms > 0 THEN ttft_ms ELSE 0 END),
			       SUM(CASE WHEN ttft_ms > 0 THEN 1 ELSE 0 END)
			FROM usage_records `+where+`
			GROUP BY provider, model, service_tier, failed, CASE WHEN CAST(COALESCE(strftime('%s', timestamp), '0') AS INTEGER) < ? THEN 0 ELSE 1 END`, append(append([]any{cutoff}, args...), cutoff)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var provider, model, tier sql.NullString
			var failed bool
			var afterCutoff, count, input, output, cached, cacheRead, cacheCreation, reasoning, total, ttftCount int
			var ttftSum float64
			if err := rows.Scan(&provider, &model, &tier, &failed, &afterCutoff, &count, &input, &output, &cached, &cacheRead, &cacheCreation, &reasoning, &total, &ttftSum, &ttftCount); err != nil {
				return err
			}
			ts := pricing.UltrafastGPT62CutoffUTC.Add(-time.Second)
			if afterCutoff != 0 {
				ts = pricing.UltrafastGPT62CutoffUTC
			}
			r := core.UsageRecord{
				Timestamp:           ts,
				Provider:            core.NullableString(provider),
				Model:               core.NullableString(model),
				Failed:              failed,
				InputTokens:         input,
				OutputTokens:        output,
				CachedTokens:        cached,
				CacheReadTokens:     cacheRead,
				CacheCreationTokens: cacheCreation,
				ReasoningTokens:     reasoning,
				TotalTokens:         total,
			}
			if tier.Valid && strings.TrimSpace(tier.String) != "" {
				v := strings.ToLower(strings.TrimSpace(tier.String))
				r.ServiceTier = &v
			}
			summary.count += count
			if failed {
				summary.failed += count
			}
			summary.input += pricing.UsageAggregateInputTokens(r)
			summary.output += output
			summary.cached += cached
			summary.reasoning += reasoning
			summary.total += pricing.UsageAggregateTotalTokens(r)
			amount, unpriced := pricing.RecordCost(r, prices)
			summary.cost = core.MathRound(summary.cost+amount, 8)
			if unpriced {
				summary.unpriced += count
			}
			summary.ttftTotal += ttftSum
			summary.ttftCount += ttftCount
		}
		return rows.Err()
	}

	// Exact per-row streaming path (still zero raw_json, zero ORDER BY).
	rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT CAST(timestamp AS TEXT),provider,model,source,service_tier,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,ttft_ms FROM usage_records `+where, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r core.UsageRecord
		var tsText string
		var provider, model, source, tier sql.NullString
		var ttft sql.NullFloat64
		if err := rows.Scan(&tsText, &provider, &model, &source, &tier, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &ttft); err != nil {
			return err
		}
		if parsed, ok := core.ParseDBTime(tsText); ok {
			r.Timestamp = parsed
		}
		r.Provider = core.NullableString(provider)
		r.Model = core.NullableString(model)
		r.Source = core.NullableString(source)
		r.TTFTMS = core.NullableFloat(ttft)
		if filters.SourceKey != nil {
			key := usageSourceKey(r.Source)
			if key == nil || *key != *filters.SourceKey {
				continue
			}
		}
		if tier.Valid && strings.TrimSpace(tier.String) != "" {
			v := strings.ToLower(strings.TrimSpace(tier.String))
			r.ServiceTier = &v
		}
		summary.add(r, prices)
	}
	return rows.Err()
}

func equalTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// Checks whether every retained usage_records row in [filters.Start, filters.End)
// sits on or after a day with no incomplete snapshots, allowing pagination total
// to reuse completeSnapRequests + uncoveredCount without scanning retained rows.
func (s *Service) retainedRecordsCoverOnlyCompleteSnapshots(ctx context.Context, filters UsageFilters) (bool, bool, error) {
	clauses := []string{"1 = 1"}
	args := []any{}
	if filters.Start != nil {
		clauses = append(clauses, "timestamp >= ?")
		args = append(args, core.DBTime(*filters.Start))
	}
	if filters.End != nil {
		clauses = append(clauses, "timestamp < ?")
		args = append(args, core.DBTime(*filters.End))
	}
	var minTSStr string
	err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT CAST(timestamp AS TEXT) FROM usage_records WHERE `+strings.Join(clauses, " AND ")+` ORDER BY timestamp ASC LIMIT 1`, args...).Scan(&minTSStr)
	if err == sql.ErrNoRows {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	minTS, ok := core.ParseDBTime(minTSStr)
	if !ok {
		return false, true, nil
	}
	minDay := snapshotMidnight(minTS).Format("2006-01-02")
	snapClauses := []string{"s.requests > 0", "s.day >= ?"}
	snapArgs := []any{minDay}
	if filters.End != nil {
		endDay := snapshotMidnight(*filters.End)
		if !endDay.Equal(*filters.End) {
			endDay = endDay.AddDate(0, 0, 1)
		}
		snapClauses = append(snapClauses, "s.day < ?")
		snapArgs = append(snapArgs, endDay.Format("2006-01-02"))
	}
	var hasIncomplete bool
	err = s.rt.ReadConn().QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM usage_snapshots s
			WHERE `+strings.Join(snapClauses, " AND ")+`
			  AND NOT EXISTS(SELECT 1 FROM usage_snapshot_days d WHERE d.day = s.day AND d.details_complete = 1)
		)`, snapArgs...).Scan(&hasIncomplete)
	if err != nil {
		return false, true, err
	}
	return !hasIncomplete, true, nil
}

func (s *Service) countRetainedUsageRecords(ctx context.Context, filters UsageFilters) (int, error) {
	where, args := usageWhere(filters)
	var total int
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_records `+where, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

type usageSummaryAccumulator struct {
	count, failed, snapshots, input, output, cached, reasoning, total, unpriced, ttftCount int
	cost, ttftTotal                                                                        float64
}

func (s *usageSummaryAccumulator) add(r core.UsageRecord, prices map[[2]string]pricing.ModelPrice) {
	count := usageRecordCount(r)
	s.count += count
	if r.Snapshot {
		s.snapshots += count
	}
	if r.Failed {
		s.failed += count
	}
	s.input += pricing.UsageAggregateInputTokens(r)
	s.output += r.OutputTokens
	s.cached += r.CachedTokens
	s.reasoning += r.ReasoningTokens
	s.total += pricing.UsageAggregateTotalTokens(r)
	amount, unpriced := pricing.RecordCost(r, prices)
	s.cost = core.MathRound(s.cost+amount, 8)
	s.unpriced += usageRecordUnpricedCount(r, unpriced)
	if r.TTFTMS != nil && *r.TTFTMS > 0 {
		s.ttftTotal += *r.TTFTMS
		if r.Snapshot {
			s.ttftCount += r.TTFTSamples
		} else {
			s.ttftCount++
		}
	}
}
func (s usageSummaryAccumulator) response(filters UsageFilters) map[string]any {
	if filters.Start == nil || filters.End == nil {
		start, end := defaultTodayRange()
		filters.Start = &start
		filters.End = &end
	}
	return map[string]any{"start": usageAPITimePtr(filters.Start), "end": usageAPITimePtr(filters.End), "total_records": s.count, "snapshot_records": s.snapshots, "contains_snapshots": s.snapshots > 0, "failed_records": s.failed, "success_records": s.count - s.failed, "input_tokens": s.input, "output_tokens": s.output, "cached_tokens": s.cached, "reasoning_tokens": s.reasoning, "total_tokens": s.total, "estimated_cost_usd": s.cost, "unpriced_records": s.unpriced, "average_ttft_ms": averageTTFTMS(s.ttftTotal, s.ttftCount)}
}
