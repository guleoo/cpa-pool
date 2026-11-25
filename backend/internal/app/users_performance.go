package app

import (
	"context"
	"database/sql"
	"strings"
)

// Stream only the fields used by the user list. Historical raw telemetry is
// neither decoded nor retained, and only today's details need current pricing.
// Keep the archive lock across detail and snapshot reads as before.
func (a *App) streamUserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	prices, err := a.priceMap(ctx)
	if err != nil {
		return nil, err
	}
	a.usageMu.Lock()
	defer a.usageMu.Unlock()
	todayStart, todayEnd := defaultTodayRange()
	result := map[string]userUsageSummary{}
	providerSeen := map[string]map[string]bool{}
	modelSeen := map[string]map[string]bool{}
	add := func(record UsageRecord) {
		if record.UsageUsername == nil || strings.TrimSpace(*record.UsageUsername) == "" {
			return
		}
		username := *record.UsageUsername
		summary := result[username]
		if summary.Providers == nil {
			summary = emptyUserUsageSummary()
			providerSeen[username] = map[string]bool{}
			modelSeen[username] = map[string]bool{}
		}
		summary.Records += usageRecordCount(record)
		if record.Failed {
			summary.FailedRecords += usageRecordCount(record)
		} else {
			summary.SuccessRecords += usageRecordCount(record)
		}
		summary.TotalTokens += usageAggregateTotalTokens(record)
		firstAt, lastAt := record.Timestamp, record.Timestamp
		if record.SnapshotFirstAt != nil {
			firstAt = *record.SnapshotFirstAt
		}
		if record.SnapshotLastAt != nil {
			lastAt = *record.SnapshotLastAt
		}
		if summary.FirstSeenAt == nil || firstAt.Before(*summary.FirstSeenAt) {
			t := firstAt
			summary.FirstSeenAt = &t
		}
		if summary.LastSeenAt == nil || lastAt.After(*summary.LastSeenAt) {
			t := lastAt
			summary.LastSeenAt = &t
			summary.LastProvider = record.Provider
			summary.LastModel = record.Model
		}
		appendUniqueString(&summary.Providers, providerSeen[username], record.Provider)
		appendUniqueString(&summary.Models, modelSeen[username], record.Model)
		if !record.Timestamp.Before(todayStart) && record.Timestamp.Before(todayEnd) {
			amount, unpriced := recordCost(record, prices)
			summary.TodayRecords += usageRecordCount(record)
			if record.Failed {
				summary.TodayFailedRecords += usageRecordCount(record)
			} else {
				summary.TodaySuccessRecords += usageRecordCount(record)
			}
			summary.TodayInputTokens += usageAggregateInputTokens(record)
			summary.TodayOutputTokens += record.OutputTokens
			summary.TodayCachedTokens += record.CachedTokens
			summary.TodayReasoningTokens += record.ReasoningTokens
			summary.TodayTotalTokens += usageAggregateTotalTokens(record)
			summary.TodayEstimatedCostUSD = mathRound(summary.TodayEstimatedCostUSD+amount, 8)
			summary.TodayUnpricedRecords += usageRecordUnpricedCount(record, unpriced)
		}
		result[username] = summary
	}
	snapshots, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil {
		return nil, err
	}
	for _, record := range snapshots {
		add(record)
	}
	projection := "CASE WHEN timestamp>=? AND timestamp<? THEN " + usagePricingProjectionSQL() + " ELSE '{}' END"
	rows, err := a.db.QueryContext(ctx, `SELECT CAST(timestamp AS TEXT),usage_username,provider,model,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,`+projection+` FROM usage_records WHERE snapshot_covered=0 AND usage_username IS NOT NULL AND trim(usage_username)<>'' ORDER BY timestamp,id`, dbTime(todayStart), dbTime(todayEnd))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r UsageRecord
		var timestamp string
		var username, provider, model sql.NullString
		if err := rows.Scan(&timestamp, &username, &provider, &model, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &r.RawJSON); err != nil {
			return nil, err
		}
		r.Timestamp, _ = parseDBTime(timestamp)
		r.UsageUsername = nullableString(username)
		r.Provider = nullableString(provider)
		r.Model = nullableString(model)
		// Price extraction is only relevant to today's estimates.
		if !r.Timestamp.Before(todayStart) && r.Timestamp.Before(todayEnd) {
			r.ServiceTier = usageServiceTier(r.RawJSON, r.Provider, nil)
		}
		add(r)
	}
	return result, rows.Err()
}
