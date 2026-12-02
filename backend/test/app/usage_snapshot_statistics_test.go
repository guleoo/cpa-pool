package apptest

import (
	"context"
	"testing"
	"time"
)

func TestArchivedUsageRemainsInFilterOptionsAndUserTotals(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	first := snapshotTestTime("2026-11-09T13:15:00+08:00")
	last := snapshotTestTime("2026-11-09T17:45:00+08:00")
	saveSnapshotMessage(t, a, snapshotMessage("options-first", "sk-snapshot-one", "openai", first.Format(time.RFC3339), false))
	saveSnapshotMessage(t, a, snapshotMessage("options-last", "sk-snapshot-one", "openai", last.Format(time.RFC3339), false))
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	if n := snapshotCount(t, a, "usage_records"); n != 0 {
		t.Fatalf("detail count=%d, want 0", n)
	}
	start, end := snapshotMidnight(first), snapshotMidnight(first).AddDate(0, 0, 1)
	options, err := a.usageOptionsResponse(ctx, &AuthUser{ID: 1, Username: "snapshot-member"}, UsageFilters{Start: &start, End: &end})
	if err != nil {
		t.Fatal(err)
	}
	providers := options["providers"].([]string)
	models := options["models"].([]string)
	descriptions := options["api_key_descriptions"].([]map[string]any)
	if len(providers) != 1 || providers[0] != "openai" || len(models) != 1 || models[0] != "snapshot-model" || len(descriptions) != 1 {
		t.Errorf("archived filter options=%v", options)
	}
	totals, err := a.userUsageSummaries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	user := totals["snapshot-member"]
	if user.Records != 2 || user.SuccessRecords != 2 || user.TotalTokens != 220 {
		t.Errorf("archived user totals=%+v", user)
	}
	if user.FirstSeenAt == nil || !user.FirstSeenAt.Equal(first) || user.LastSeenAt == nil || !user.LastSeenAt.Equal(last) {
		t.Errorf("first/last timestamps=%v/%v, want %v/%v", user.FirstSeenAt, user.LastSeenAt, first, last)
	}
}

func TestUsageStatisticsCombineWeightedSnapshotsWithDetails(t *testing.T) {
	t.Parallel()
	provider, model, username, description, endpoint := "claude", "test-model", "member", "MyKey", "/v1/messages"
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, appTimeLocation)
	end := start.Add(24 * time.Hour)
	ttftSum, detailTTFT, frozen, failedCost := 900.0, 500.0, 1.25, 0.25
	records := []UsageRecord{
		{Timestamp: start, UsageUsername: &username, APIKeyDescription: &description, Provider: &provider, Model: &model, Snapshot: true, RecordCount: 10, FrozenCostUSD: &frozen, UnpricedCount: 2, TTFTMS: &ttftSum, TTFTSamples: 3, InputTokens: 1000, CachedTokens: 200, CacheReadTokens: 200, CacheCreationTokens: 100, OutputTokens: 100, ReasoningTokens: 20, TotalTokens: 1120},
		{Timestamp: start, UsageUsername: &username, APIKeyDescription: &description, Provider: &provider, Model: &model, Snapshot: true, RecordCount: 4, Failed: true, FrozenCostUSD: &failedCost, UnpricedCount: 1, InputTokens: 100, TotalTokens: 100},
		{Timestamp: start.Add(3 * time.Hour), UsageUsername: &username, APIKeyDescription: &description, Provider: &provider, Model: &model, Endpoint: &endpoint, TTFTMS: &detailTTFT, InputTokens: 10, CacheReadTokens: 20, CacheCreationTokens: 30, OutputTokens: 5, ReasoningTokens: 7, TotalTokens: 15},
	}
	prices := map[[2]string]ModelPrice{priceKey(provider, model): {Provider: provider, Model: model, InputUSDPerMillion: 1, OutputUSDPerMillion: 2, CacheReadUSDPerMillion: 0.5, CacheCreationUSDPerMillion: 1.25}}
	filters := UsageFilters{Start: &start, End: &end}
	summary := usageSummaryFromRecords(filters, records, prices)
	for field, want := range map[string]int{"total_records": 15, "success_records": 11, "failed_records": 4, "snapshot_records": 14, "unpriced_records": 3, "input_tokens": 1160, "total_tokens": 1292, "cached_tokens": 200, "output_tokens": 105} {
		if got := summary[field].(int); got != want {
			t.Errorf("%s = %d, want %d", field, got, want)
		}
	}
	if got := summary["average_ttft_ms"].(*float64); got == nil || *got != 350 {
		t.Errorf("TTFT = %v, want 350", got)
	}
	if got := summary["estimated_cost_usd"].(float64); got != 1.5000675 {
		t.Errorf("cost = %.8f, want 1.50006750", got)
	}
	if !summary["contains_snapshots"].(bool) {
		t.Error("summary must identify snapshots")
	}
	trends := trendPointsFromRecords(filters, records, prices)
	if len(trends) != 1 || trends[0]["bucket"] != "2026-11-01" || trends[0]["records"] != 15 || trends[0]["failed_records"] != 4 {
		t.Errorf("daily weighted trends = %#v", trends)
	}
	rankings := rankingFromRecords(records, prices, "api_key_description", nil)["items"].([]map[string]any)
	if len(rankings) != 1 || rankings[0]["records"] != 15 || rankings[0]["failed_records"] != 4 || rankings[0]["total_tokens"] != 1292 {
		t.Errorf("weighted rankings = %#v", rankings)
	}
	distributions := distributionsFromRecords(records, prices)
	providers := distributions["providers"].([]map[string]any)
	if len(providers) != 1 || providers[0]["records"] != 15 {
		t.Errorf("weighted provider distribution = %#v", providers)
	}
	endpoints := distributions["endpoints"].([]map[string]any)
	if len(endpoints) != 2 || endpoints[0]["key"] != "unknown" || endpoints[0]["records"] != 14 || endpoints[1]["key"] != endpoint || endpoints[1]["records"] != 1 {
		t.Errorf("endpoint distribution must retain legacy snapshots as unknown: %#v", endpoints)
	}
}

func TestSnapshotCostsStayFrozenAfterPriceChanges(t *testing.T) {
	t.Parallel()
	provider, model, cost := "openai", "gpt-image-test", 42.0
	record := UsageRecord{Snapshot: true, RecordCount: 50, Provider: &provider, Model: &model, FrozenCostUSD: &cost, UnpricedCount: 7}
	for _, price := range []float64{1, 1000} {
		prices := map[[2]string]ModelPrice{priceKey(provider, model): {InputUSDPerMillion: price, OutputUSDPerMillion: price}}
		amount, unpriced := recordCost(record, prices)
		if amount != 42 || !unpriced {
			t.Errorf("frozen cost=(%v,%v), want (42,true)", amount, unpriced)
		}
	}
}

func TestDetailOnlyTrendsKeepHourlyPrecision(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, appTimeLocation)
	end := start.Add(24 * time.Hour)
	records := []UsageRecord{{Timestamp: start.Add(time.Hour)}, {Timestamp: start.Add(2 * time.Hour)}}
	points := trendPointsFromRecords(UsageFilters{Start: &start, End: &end}, records, nil)
	if len(points) != 2 || points[0]["bucket"] != "2026-11-01 01:00" || points[1]["bucket"] != "2026-11-01 02:00" {
		t.Errorf("detail hourly precision changed: %#v", points)
	}
}
