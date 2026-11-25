package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
)

var usageDiagnosticSecret = regexp.MustCompile(`(?i)(bearer\s+)[^\s,;"'<>]+|\bsk-[a-zA-Z0-9_-]+|((?:api[_-]?key|token|password|secret)\s*[=:]\s*)[^\s,;"'<>]+`)

// Only explicitly supported presentation fields leave raw telemetry. Never
// expose an arbitrary nested payload in a list response.
func usagePresentationFields(record UsageRecord, redaction usageRedactionOptions) map[string]any {
	var raw map[string]any
	_ = json.Unmarshal([]byte(record.RawJSON), &raw)
	text := func(keys ...string) *string {
		for _, key := range keys {
			if value, ok := raw[key].(string); ok && strings.TrimSpace(value) != "" {
				value = strings.TrimSpace(value)
				return &value
			}
		}
		return nil
	}
	var code *int
	for _, key := range []string{"fail_status_code", "failStatusCode"} {
		if n, ok := raw[key].(float64); ok && n >= 100 && n <= 599 && n == float64(int(n)) {
			v := int(n)
			code = &v
			break
		}
	}
	var summary *string
	// Upstream messages may include credential/account data. Restrict textual
	// diagnostics to admin scope, and remove common credential representations.
	if !redaction.MaskSource && !redaction.MaskAuthIndex {
		if value := text("fail_summary", "failSummary"); value != nil {
			sanitized := *value
			for _, key := range []string{"api_key", "apiKey", "authorization", "access_token", "refresh_token", "source"} {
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
	}
	return map[string]any{"requested_model": text("requested_model", "requestedModel"), "resolved_model": text("resolved_model", "resolvedModel"), "response_model": text("response_model", "responseModel"), "fail_status_code": code, "fail_summary": summary}
}

// Summaries scan only pricing and metric fields. Raw telemetry can contain large
// payloads: SQLite projects just the tier identity before crossing into Go.
func (a *App) filteredUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]ModelPrice) (map[string]any, error) {
	projection := usagePricingProjectionSQL()
	where, args := usageWhere(filters)
	rows, err := a.db.QueryContext(ctx, `SELECT provider,model,source,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,ttft_ms,`+projection+` FROM usage_records `+where+` ORDER BY timestamp, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var summary usageSummaryAccumulator
	for rows.Next() {
		var r UsageRecord
		var provider, model, source sql.NullString
		var ttft sql.NullFloat64
		if err := rows.Scan(&provider, &model, &source, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &ttft, &r.RawJSON); err != nil {
			return nil, err
		}
		r.Provider = nullableString(provider)
		r.Model = nullableString(model)
		r.Source = nullableString(source)
		r.TTFTMS = nullableFloat(ttft)
		if filters.SourceKey != nil {
			key := usageSourceKey(r.Source)
			if key == nil || *key != *filters.SourceKey {
				continue
			}
		}
		r.ServiceTier = usageServiceTier(r.RawJSON, r.Provider, nil)
		summary.add(r, prices)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return summary.response(filters), nil
}

type usageSummaryAccumulator struct {
	count, failed, snapshots, input, output, cached, reasoning, total, unpriced, ttftCount int
	cost, ttftTotal                                                                        float64
}

func (s *usageSummaryAccumulator) add(r UsageRecord, prices map[[2]string]ModelPrice) {
	count := usageRecordCount(r)
	s.count += count
	if r.Snapshot {
		s.snapshots += count
	}
	if r.Failed {
		s.failed += count
	}
	s.input += usageAggregateInputTokens(r)
	s.output += r.OutputTokens
	s.cached += r.CachedTokens
	s.reasoning += r.ReasoningTokens
	s.total += usageAggregateTotalTokens(r)
	amount, unpriced := recordCost(r, prices)
	s.cost = mathRound(s.cost+amount, 8)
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
