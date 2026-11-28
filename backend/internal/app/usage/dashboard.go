package usage

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Dashboard views stream uncovered details and columnar snapshots directly into
// compact accumulators without duplicating large slices in memory.
func (s *Service) usageDashboard(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	realtime := r.URL.Query().Get("realtime") == "true"
	if s.checkUsageETag(r.Context(), w, r, "dashboard", user, scope, realtime) {
		return nil
	}
	includeOptions := r.URL.Query().Get("include_options") != "false"
	result, err := s.usageDashboardResponseWithOptions(r.Context(), filters, user, realtime, includeOptions, time.Now())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, result)
	return nil
}

func (s *Service) usageDashboardResponse(ctx context.Context, filters UsageFilters, user *core.AuthUser, realtime bool, now time.Time) (map[string]any, error) {
	return s.usageDashboardResponseWithOptions(ctx, filters, user, realtime, true, now)
}

type trendAgg struct {
	records, failed, tokens int
	cost                    float64
}

type rankAgg struct {
	label       string
	userID      *int
	description *string
	records     int
	failed      int
	tokens      int
	cost        float64
}

type distAgg struct {
	records, tokens int
	cost            float64
}

func (s *Service) usageDashboardResponseWithOptions(ctx context.Context, filters UsageFilters, user *core.AuthUser, realtime, includeOptions bool, now time.Time) (map[string]any, error) {
	scope := accessScope(user, filters.Scope)
	main, err := s.scopedFilters(ctx, normalizedUsageFilters(filters), scope)
	if err != nil {
		return nil, err
	}
	today := main
	todayStart := snapshotMidnight(now)
	todayEnd := todayStart.AddDate(0, 0, 1)
	today.Start, today.End = &todayStart, &todayEnd
	failed := main
	failure := true
	failed.Failed = &failure
	ranges := []UsageFilters{main, today, failed}
	if realtime {
		recent := main
		recentStart := now.Add(-30 * time.Minute)
		recent.Start, recent.End = &recentStart, &now
		ranges = append(ranges, recent)
	}

	if err := core.RLockUsage(ctx, &s.rt.UsageMu); err != nil {
		return nil, err
	}
	endOfSnapshots, hasSnapshotsEnd, err := s.snapshotEndBoundary(ctx)
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return nil, err
	}
	for i := range ranges {
		ranges[i] = normalizeSnapshotFiltersWithBoundary(ranges[i], endOfSnapshots, hasSnapshotsEnd)
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return nil, err
	}
	users, err := s.userLookup(ctx, scope)
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return nil, err
	}

	mainFilter := ranges[0]
	todayFilter := ranges[1]
	failedFilter := ranges[2]
	var realtimeFilter UsageFilters
	if realtime {
		realtimeFilter = ranges[3]
	}

	mainHourly := mainFilter.Start != nil && mainFilter.End != nil && mainFilter.End.Sub(*mainFilter.Start) <= 48*time.Hour
	todayHourly := todayFilter.Start != nil && todayFilter.End != nil && todayFilter.End.Sub(*todayFilter.Start) <= 48*time.Hour
	failedHourly := failedFilter.Start != nil && failedFilter.End != nil && failedFilter.End.Sub(*failedFilter.Start) <= 48*time.Hour

	var mainSummary, failedSummary, realtimeSummary usageSummaryAccumulator
	mainTrendsHourly := map[string]*trendAgg{}
	mainTrendsDaily := map[string]*trendAgg{}
	todayTrendsHourly := map[string]*trendAgg{}
	todayTrendsDaily := map[string]*trendAgg{}
	failedTrendsHourly := map[string]*trendAgg{}
	failedTrendsDaily := map[string]*trendAgg{}
	mainHasSnapshots, todayHasSnapshots, failedHasSnapshots := false, false, false

	userRanks := map[string]*rankAgg{}
	keyRanks := map[string]*rankAgg{}
	modelRanks := map[string]*rankAgg{}
	provDist := map[string]*distAgg{}
	modelDist := map[string]*distAgg{}
	epDist := map[string]*distAgg{}
	failedEpDist := map[string]*distAgg{}

	addTrend := func(m map[string]*trendAgg, bucket string, count, failedCount, tokens int, cost float64) {
		agg := m[bucket]
		if agg == nil {
			agg = &trendAgg{}
			m[bucket] = agg
		}
		agg.records += count
		agg.failed += failedCount
		agg.tokens += tokens
		agg.cost = core.MathRound(agg.cost+cost, 8)
	}
	addDist := func(m map[string]*distAgg, key string, count, tokens int, cost float64) {
		agg := m[key]
		if agg == nil {
			agg = &distAgg{}
			m[key] = agg
		}
		agg.records += count
		agg.tokens += tokens
		agg.cost = core.MathRound(agg.cost+cost, 8)
	}
	addRank := func(m map[string]*rankAgg, key, label string, userID *int, desc *string, count, failedCount, tokens int, cost float64) {
		agg := m[key]
		if agg == nil {
			agg = &rankAgg{label: label, userID: userID, description: desc}
			m[key] = agg
		}
		agg.records += count
		agg.failed += failedCount
		agg.tokens += tokens
		agg.cost = core.MathRound(agg.cost+cost, 8)
	}

	inFilter := func(r core.UsageRecord, f UsageFilters) bool {
		if f.Start != nil && r.Timestamp.Before(*f.Start) {
			return false
		}
		if f.End != nil && !r.Timestamp.Before(*f.End) {
			return false
		}
		if f.Failed != nil && r.Failed != *f.Failed {
			return false
		}
		return true
	}

	consume := func(r core.UsageRecord) {
		amount, unpriced := pricing.RecordCost(r, prices)
		r.StatisticCost = &core.UsageComputedCost{Amount: amount, Unpriced: unpriced}
		count := usageRecordCount(r)
		failedCount := 0
		if r.Failed {
			failedCount = count
		}
		tokens := pricing.UsageAggregateTotalTokens(r)
		ts := r.Timestamp.In(core.TimeLocation)
		dayBucket := ts.Format("2006-01-02")
		hourBucket := ""
		if !r.Snapshot {
			hourBucket = ts.Format("2006-01-02 15:00")
		}

		if inFilter(r, mainFilter) {
			if r.Snapshot {
				mainHasSnapshots = true
			}
			mainSummary.add(r, prices)
			addTrend(mainTrendsDaily, dayBucket, count, failedCount, tokens, amount)
			if mainHourly && !r.Snapshot {
				addTrend(mainTrendsHourly, hourBucket, count, failedCount, tokens, amount)
			}

			prov := core.ValueOr(r.Provider, "unknown")
			mod := core.ValueOr(r.Model, "unknown")
			ep := core.ValueOr(r.Endpoint, "unknown")
			addDist(provDist, prov, count, tokens, amount)
			addDist(modelDist, mod, count, tokens, amount)
			addDist(epDist, ep, count, tokens, amount)
			addRank(modelRanks, prov+"::"+mod, prov+" / "+mod, nil, nil, count, failedCount, tokens, amount)

			descStr := ""
			if r.APIKeyDescription != nil {
				descStr = strings.TrimSpace(*r.APIKeyDescription)
			}
			if descStr == "" {
				addRank(keyRanks, "unlabeled", "未设置 KEY 描述", nil, nil, count, failedCount, tokens, amount)
			} else {
				val := descStr
				addRank(keyRanks, descStr, descStr, nil, &val, count, failedCount, tokens, amount)
			}
			if scope.IsAdmin && r.UsageUsername != nil {
				if info, ok := users[*r.UsageUsername]; ok {
					id := info.ID
					addRank(userRanks, strconv.Itoa(id), info.Name, &id, nil, count, failedCount, tokens, amount)
				} else {
					addRank(userRanks, *r.UsageUsername, *r.UsageUsername, nil, nil, count, failedCount, tokens, amount)
				}
			}
		}

		if inFilter(r, todayFilter) {
			if r.Snapshot {
				todayHasSnapshots = true
			}
			addTrend(todayTrendsDaily, dayBucket, count, failedCount, tokens, amount)
			if todayHourly && !r.Snapshot {
				addTrend(todayTrendsHourly, hourBucket, count, failedCount, tokens, amount)
			}
		}

		if inFilter(r, failedFilter) {
			if r.Snapshot {
				failedHasSnapshots = true
			}
			failedSummary.add(r, prices)
			addTrend(failedTrendsDaily, dayBucket, count, failedCount, tokens, amount)
			if failedHourly && !r.Snapshot {
				addTrend(failedTrendsHourly, hourBucket, count, failedCount, tokens, amount)
			}
			addDist(failedEpDist, core.ValueOr(r.Endpoint, "unknown"), count, tokens, amount)
		}

		if realtime && inFilter(r, realtimeFilter) {
			realtimeSummary.add(r, prices)
		}
	}

	// Stream uncovered usage_records (zero raw_json, zero slice buffering).
	base := ranges[0]
	base.Start, base.End, base.Failed = nil, nil, nil
	base.UncoveredOnly = base.SourceKey == nil && base.RequestID == nil
	where, args := usageWhere(base)
	periods := make([]string, 0, len(ranges))
	seenPeriods := map[string]bool{}
	for _, f := range ranges {
		key := core.DBTime(*f.Start) + "/" + core.DBTime(*f.End)
		if seenPeriods[key] {
			continue
		}
		seenPeriods[key] = true
		periods = append(periods, "(timestamp>=? AND timestamp<?)")
		args = append(args, core.DBTime(*f.Start), core.DBTime(*f.End))
	}
	query := `SELECT CAST(timestamp AS TEXT), usage_username, api_key_description, provider, model, endpoint, source,
		ttft_ms, failed, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
		reasoning_tokens, total_tokens, service_tier FROM usage_records ` + where + ` AND (` + strings.Join(periods, " OR ") + `)`
	rows, err := s.rt.ReadConn().QueryContext(ctx, query, args...)
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return nil, err
	}
	for rows.Next() {
		var r core.UsageRecord
		var tsText string
		var username, desc, provider, model, endpoint, source, tier sql.NullString
		var ttft sql.NullFloat64
		if err := rows.Scan(&tsText, &username, &desc, &provider, &model, &endpoint, &source, &ttft, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &tier); err != nil {
			rows.Close()
			s.rt.UsageMu.RUnlock()
			return nil, err
		}
		r.Timestamp, _ = core.ParseDBTime(tsText)
		r.UsageUsername = core.NullableString(username)
		r.APIKeyDescription = core.NullableString(desc)
		r.Provider = core.NullableString(provider)
		r.Model = core.NullableString(model)
		r.Endpoint = core.NullableString(endpoint)
		r.Source = core.NullableString(source)
		r.TTFTMS = core.NullableFloat(ttft)
		if tier.Valid && strings.TrimSpace(tier.String) != "" {
			v := strings.ToLower(strings.TrimSpace(tier.String))
			r.ServiceTier = &v
		}
		if base.SourceKey != nil {
			key := usageSourceKey(r.Source)
			if key == nil || *key != *base.SourceKey {
				continue
			}
		}
		consume(r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		s.rt.UsageMu.RUnlock()
		return nil, err
	}
	rows.Close()

	// Stream columnar snapshots directly (zero JSON parsing, zero intermediate slice).
	if base.SourceKey == nil && base.RequestID == nil {
		snapshotFilters := base
		start, end := *ranges[0].Start, *ranges[0].End
		for _, f := range ranges {
			if f.Start.Before(start) {
				start = *f.Start
			}
			if f.End.After(end) {
				end = *f.End
			}
		}
		snapshotFilters.Start, snapshotFilters.End = &start, &end
		if err := s.streamSnapshotUsageRecords(ctx, snapshotFilters, consume); err != nil {
			s.rt.UsageMu.RUnlock()
			return nil, err
		}
	}
	s.rt.UsageMu.RUnlock()

	buildTrends := func(hourlyMap, dailyMap map[string]*trendAgg, allowHourly, hasSnaps bool) []map[string]any {
		m := dailyMap
		if allowHourly && !hasSnaps {
			m = hourlyMap
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		points := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			agg := m[k]
			points = append(points, map[string]any{
				"bucket":             k,
				"records":            agg.records,
				"failed_records":     agg.failed,
				"total_tokens":       agg.tokens,
				"estimated_cost_usd": agg.cost,
			})
		}
		return points
	}

	buildRanking := func(m map[string]*rankAgg, groupBy string, byCost bool) map[string]any {
		items := make([]map[string]any, 0, len(m))
		for k, agg := range m {
			items = append(items, rankingItem(k, agg.label, agg.records, agg.failed, agg.tokens, agg.cost, agg.userID, agg.description))
		}
		sort.Slice(items, func(i, j int) bool {
			if byCost {
				lc, rc := items[i]["estimated_cost_usd"].(float64), items[j]["estimated_cost_usd"].(float64)
				if lc != rc {
					return lc > rc
				}
			}
			lt, rt := items[i]["total_tokens"].(int), items[j]["total_tokens"].(int)
			if lt == rt {
				return items[i]["records"].(int) > items[j]["records"].(int)
			}
			return lt > rt
		})
		if len(items) > 20 {
			items = items[:20]
		}
		return map[string]any{"group_by": groupBy, "items": items}
	}

	buildDist := func(m map[string]*distAgg) []map[string]any {
		items := make([]map[string]any, 0, len(m))
		for k, agg := range m {
			items = append(items, map[string]any{
				"key":                k,
				"label":              k,
				"records":            agg.records,
				"total_tokens":       agg.tokens,
				"estimated_cost_usd": agg.cost,
			})
		}
		sort.Slice(items, func(i, j int) bool { return items[i]["records"].(int) > items[j]["records"].(int) })
		if len(items) > 20 {
			items = items[:20]
		}
		return items
	}

	apiKeyRanking := buildRanking(keyRanks, "api_key_description", false)
	userRanking := map[string]any{"group_by": "user", "items": []any{}}
	if scope.IsAdmin {
		userRanking = buildRanking(userRanks, "user", false)
	}
	costRanking := buildRanking(modelRanks, "model", true)
	if scope.IsAdmin {
		costRanking = buildRanking(userRanks, "user", true)
	}

	overview := map[string]any{
		"summary":                     mainSummary.response(mainFilter),
		"trends":                      buildTrends(mainTrendsHourly, mainTrendsDaily, mainHourly, mainHasSnapshots),
		"user_ranking":                userRanking,
		"api_key_description_ranking": apiKeyRanking,
		"api_key_ranking":             apiKeyRanking,
		"model_ranking":               buildRanking(modelRanks, "model", false),
		"distributions": map[string]any{
			"providers": buildDist(provDist),
			"models":    buildDist(modelDist),
			"endpoints": buildDist(epDist),
		},
	}
	if includeOptions {
		options, err := s.usageOptionsResponse(ctx, user, usageOptionFilters(filters))
		if err != nil {
			return nil, err
		}
		overview["options"] = options
	}

	result := map[string]any{
		"overview":         overview,
		"cost_ranking":     costRanking,
		"today_trends":     buildTrends(todayTrendsHourly, todayTrendsDaily, todayHourly, todayHasSnapshots),
		"failed_summary":   failedSummary.response(failedFilter),
		"failed_trends":    buildTrends(failedTrendsHourly, failedTrendsDaily, failedHourly, failedHasSnapshots),
		"failed_endpoints": buildDist(failedEpDist),
		"realtime_summary": nil,
	}
	if realtime {
		result["realtime_summary"] = realtimeSummary.response(realtimeFilter)
	}
	return result, nil
}
