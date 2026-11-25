package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Dashboard views share the same detail/snapshot read and per-request pricing.
// Each view retains its own date normalization, status filter and chart grain.
func (a *App) usageDashboard(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *AuthUser) error {
	result, err := a.usageDashboardResponse(r.Context(), filters, user, r.URL.Query().Get("realtime") == "true", time.Now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func usageRangeRecords(records []UsageRecord, filters UsageFilters) []UsageRecord {
	result := make([]UsageRecord, 0)
	for _, record := range records {
		if filters.Start != nil && record.Timestamp.Before(*filters.Start) {
			continue
		}
		if filters.End != nil && !record.Timestamp.Before(*filters.End) {
			continue
		}
		if filters.Failed != nil && record.Failed != *filters.Failed {
			continue
		}
		result = append(result, record)
	}
	return result
}

func usageOverviewFromRecords(filters UsageFilters, records []UsageRecord, prices map[[2]string]ModelPrice, users map[string]userInfo, admin bool) map[string]any {
	apiKeys := rankingFromRecords(records, prices, "api_key_description", users)
	userRanking := map[string]any{"group_by": "user", "items": []any{}}
	if admin {
		userRanking = rankingFromRecords(records, prices, "user", users)
	}
	return map[string]any{
		"summary":      usageSummaryFromRecords(filters, records, prices),
		"trends":       trendPointsFromRecords(filters, records, prices),
		"user_ranking": userRanking, "api_key_description_ranking": apiKeys, "api_key_ranking": apiKeys,
		"model_ranking": rankingFromRecords(records, prices, "model", users),
		"distributions": distributionsFromRecords(records, prices),
	}
}

func (a *App) usageDashboardResponse(ctx context.Context, filters UsageFilters, user *AuthUser, realtime bool, now time.Time) (map[string]any, error) {
	scope := accessScope(user, filters.Scope)
	main, err := a.scopedFilters(ctx, normalizedUsageFilters(filters), scope)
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
	records, ranges, prices, err := a.dashboardUsageRecords(ctx, ranges)
	if err != nil {
		return nil, err
	}
	users, err := a.userLookup(ctx, scope)
	if err != nil {
		return nil, err
	}
	options, err := a.usageOptionsResponse(ctx, user, usageOptionFilters(filters))
	if err != nil {
		return nil, err
	}
	mainRecords := usageRangeRecords(records, ranges[0])
	overview := usageOverviewFromRecords(ranges[0], mainRecords, prices, users, scope.IsAdmin)
	costGroup := "model"
	if scope.IsAdmin {
		costGroup = "user"
	}
	overview["options"] = options
	todayRecords, failedRecords := usageRangeRecords(records, ranges[1]), usageRangeRecords(records, ranges[2])
	failedDistributions := distributionsFromRecords(failedRecords, prices)
	result := map[string]any{
		"overview":         overview,
		"cost_ranking":     costRankingFromRecords(mainRecords, prices, costGroup, users),
		"today_trends":     trendPointsFromRecords(ranges[1], todayRecords, prices),
		"failed_summary":   usageSummaryFromRecords(ranges[2], failedRecords, prices),
		"failed_trends":    trendPointsFromRecords(ranges[2], failedRecords, prices),
		"failed_endpoints": failedDistributions["endpoints"],
		"realtime_summary": nil,
	}
	if realtime {
		result["realtime_summary"] = usageSummaryFromRecords(ranges[3], usageRangeRecords(records, ranges[3]), prices)
	}
	return result, nil
}

func (a *App) dashboardUsageRecords(ctx context.Context, ranges []UsageFilters) ([]UsageRecord, []UsageFilters, map[[2]string]ModelPrice, error) {
	if err := lockUsageForCollector(ctx, &a.usageMu); err != nil {
		return nil, nil, nil, err
	}
	defer a.usageMu.Unlock()
	for i := range ranges {
		normalized, err := a.normalizeSnapshotFilters(ctx, ranges[i])
		if err != nil {
			return nil, nil, nil, err
		}
		ranges[i] = normalized
	}
	// Status is selected per view: the failure panel intentionally overrides a
	// main "success only" filter. Other dimensions are identical across views.
	base := ranges[0]
	base.Start, base.End, base.Failed = nil, nil, nil
	base.UncoveredOnly = base.SourceKey == nil && base.RequestID == nil
	where, args := usageWhere(base)
	periods := make([]string, 0, len(ranges))
	seen := map[string]bool{}
	for _, f := range ranges {
		key := dbTime(*f.Start) + "/" + dbTime(*f.End)
		if seen[key] {
			continue
		}
		seen[key] = true
		periods = append(periods, "(timestamp>=? AND timestamp<?)")
		args = append(args, dbTime(*f.Start), dbTime(*f.End))
	}
	query := usageRecordSelectSQL(usagePricingProjectionSQL()) + " " + where + " AND (" + strings.Join(periods, " OR ") + ") ORDER BY timestamp,id"
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, nil, err
	}
	records, err := scanUsageRecords(rows)
	rows.Close()
	if err != nil {
		return nil, nil, nil, err
	}
	records = applyUsagePostFilters(records, base)
	// Snapshot rows are small, but are still selected only for the union range.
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
	snapshots, err := a.snapshotUsageRecords(ctx, snapshotFilters)
	if err != nil {
		return nil, nil, nil, err
	}
	records = append(records, snapshots...)
	sort.SliceStable(records, func(i, j int) bool { return records[i].Timestamp.Before(records[j].Timestamp) })
	prices, err := a.priceMap(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	for i := range records {
		amount, unpriced := recordCost(records[i], prices)
		records[i].statisticCost = &usageComputedCost{amount, unpriced}
	}
	return records, ranges, prices, nil
}
