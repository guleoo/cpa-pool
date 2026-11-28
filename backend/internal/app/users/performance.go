package users

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/usage"
	"context"
	"database/sql"
	"strings"
)

// Stream only the fields used by the user list using columnar snapshots and
// materialized scalar columns (zero raw_json, zero JSON decoding).
func (s *Service) streamUserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return nil, err
	}
	s.rt.UsageMu.RLock()
	defer s.rt.UsageMu.RUnlock()
	todayStart, todayEnd := usage.DefaultTodayRange()
	result := map[string]userUsageSummary{}
	providerSeen := map[string]map[string]bool{}
	modelSeen := map[string]map[string]bool{}
	add := func(record core.UsageRecord) {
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
		summary.Records += usage.RecordCount(record)
		if record.Failed {
			summary.FailedRecords += usage.RecordCount(record)
		} else {
			summary.SuccessRecords += usage.RecordCount(record)
		}
		summary.TotalTokens += pricing.UsageAggregateTotalTokens(record)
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
			amount, unpriced := pricing.RecordCost(record, prices)
			summary.TodayRecords += usage.RecordCount(record)
			if record.Failed {
				summary.TodayFailedRecords += usage.RecordCount(record)
			} else {
				summary.TodaySuccessRecords += usage.RecordCount(record)
			}
			summary.TodayInputTokens += pricing.UsageAggregateInputTokens(record)
			summary.TodayOutputTokens += record.OutputTokens
			summary.TodayCachedTokens += record.CachedTokens
			summary.TodayReasoningTokens += record.ReasoningTokens
			summary.TodayTotalTokens += pricing.UsageAggregateTotalTokens(record)
			summary.TodayEstimatedCostUSD = core.MathRound(summary.TodayEstimatedCostUSD+amount, 8)
			summary.TodayUnpricedRecords += usage.RecordUnpricedCount(record, unpriced)
		}
		result[username] = summary
	}

	if err := s.deps.Usage.StreamSnapshotUsageRecords(ctx, usage.UsageFilters{}, add); err != nil {
		return nil, err
	}

	rows, err := s.rt.ReadConn().QueryContext(ctx, `
		SELECT CAST(timestamp AS TEXT), usage_username, provider, model, failed,
		       input_tokens, output_tokens, cached_tokens, cache_read_tokens,
		       cache_creation_tokens, reasoning_tokens, total_tokens, service_tier
		FROM usage_records
		WHERE snapshot_covered = 0 AND usage_username IS NOT NULL AND trim(usage_username) <> ''
		ORDER BY timestamp, id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r core.UsageRecord
		var timestamp string
		var username, provider, model, tier sql.NullString
		if err := rows.Scan(&timestamp, &username, &provider, &model, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &tier); err != nil {
			return nil, err
		}
		r.Timestamp, _ = core.ParseDBTime(timestamp)
		r.UsageUsername = core.NullableString(username)
		r.Provider = core.NullableString(provider)
		r.Model = core.NullableString(model)
		if tier.Valid && strings.TrimSpace(tier.String) != "" {
			v := strings.ToLower(strings.TrimSpace(tier.String))
			r.ServiceTier = &v
		}
		add(r)
	}
	return result, rows.Err()
}
