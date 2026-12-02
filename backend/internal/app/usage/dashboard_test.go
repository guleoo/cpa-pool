package usage

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func dashboardBaseline(t *testing.T, a *Service, f UsageFilters, user *core.AuthUser) (UsageFilters, []core.UsageRecord, map[[2]string]pricing.ModelPrice, map[string]userInfo) {
	t.Helper()
	ctx := context.Background()
	scope := accessScope(user, f.Scope)
	scoped, err := a.scopedFilters(ctx, normalizedUsageFilters(f), scope)
	if err != nil {
		t.Fatal(err)
	}
	scoped, err = a.normalizeSnapshotFilters(ctx, scoped)
	if err != nil {
		t.Fatal(err)
	}
	records, err := a.filteredUsageRecords(ctx, scoped, "timestamp ASC")
	if err != nil {
		t.Fatal(err)
	}
	snapshots, err := a.snapshotUsageRecords(ctx, scoped)
	if err != nil {
		t.Fatal(err)
	}
	records = append(records, snapshots...)
	sort.SliceStable(records, func(i, j int) bool { return records[i].Timestamp.Before(records[j].Timestamp) })
	prices, err := a.deps.Pricing.PriceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	users, err := a.userLookup(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	return scoped, records, prices, users
}
func dashboardJSONEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	g, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	w, e := json.Marshal(want)
	if e != nil {
		t.Fatal(e)
	}
	// Ranking ties have no key tie-breaker in the existing implementation.
	// Compare those collections by key while retaining trend/date array order.
	var gv, wv any
	_ = json.Unmarshal(g, &gv)
	_ = json.Unmarshal(w, &wv)
	normalizeDashboardRankings(gv)
	normalizeDashboardRankings(wv)
	g, _ = json.Marshal(gv)
	w, _ = json.Marshal(wv)
	if string(g) != string(w) {
		t.Fatalf("%s mismatch\ngot %s\nwant %s", label, g, w)
	}
}

func TestDashboardMatchesIndependentFullTelemetryQueries(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today := snapshotMidnight(time.Now())
	now := today.Add(12 * time.Hour)
	_, err := a.rt.DB.Exec(`INSERT INTO users(username,created_at,updated_at) VALUES ('other',?,?)`, core.DBTime(now), core.DBTime(now))
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.rt.DB.Exec(`INSERT INTO user_api_keys(api_key_hash,user_id,api_key,description,created_at,updated_at) VALUES (?,2,'sk-other','other key',?,?)`, core.HashAPIKey("sk-other"), core.DBTime(now), core.DBTime(now))
	if err != nil {
		t.Fatal(err)
	}
	old := today.AddDate(0, 0, -20)
	saveSnapshotMessage(t, a, snapshotMessage("old-success", "sk-snapshot-one", "openai", old.Add(time.Hour).Format(time.RFC3339), false))
	saveSnapshotMessage(t, a, snapshotMessage("old-failure", "sk-snapshot-two", "openai", old.Add(2*time.Hour).Format(time.RFC3339), true))
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	_, err = a.rt.DB.Exec(`UPDATE model_prices SET fast_enabled=1,fast_input_usd_per_million=9,fast_output_usd_per_million=11,long_context_threshold_tokens=200,long_context_input_usd_per_million=13,long_context_output_usd_per_million=17 WHERE provider='openai'`)
	if err != nil {
		t.Fatal(err)
	}
	for i, stamp := range []time.Time{today.AddDate(0, 0, -1).Add(12 * time.Hour), today.Add(time.Hour), now.Add(-20 * time.Minute), now.Add(-5 * time.Minute), now, now.Add(time.Hour)} {
		key := "sk-snapshot-one"
		if i == 1 {
			key = "sk-other"
		}
		if i == 3 {
			key = "sk-unbound"
		}
		input := 100
		if i == 2 {
			input = 400
		}
		raw, _ := json.Marshal(map[string]any{"request_id": fmt.Sprint("live-", i), "api_key": key, "provider": "openai", "model": "snapshot-model", "timestamp": stamp.Format(time.RFC3339), "failed": i%2 == 0, "input_tokens": input, "output_tokens": 10, "cached_tokens": 15, "total_tokens": input + 10, "request_service_tier": "priority", "source": "account@example.com", "auth_type": "oauth", "ttft_ms": 30, "extra": strings.Repeat("payload", 100)})
		saveSnapshotMessage(t, a, raw)
	}
	admin := &core.AuthUser{ID: 1, Username: "snapshot-member", IsAdmin: true}
	member := &core.AuthUser{ID: 1, Username: "snapshot-member"}
	fFalse := false
	model := "snapshot-model"
	source := usageSourceKey(stringPtrNonEmpty("account@example.com"))
	userID := 1
	cases := []struct {
		name     string
		f        UsageFilters
		user     *core.AuthUser
		realtime bool
	}{
		{"default today", UsageFilters{Scope: "admin"}, admin, true},
		{"success main failure override", UsageFilters{Scope: "admin", Start: &today, End: &now, Failed: &fFalse}, admin, true},
		{"old partial day snapshots", UsageFilters{Scope: "admin", Start: timePointer(old.Add(30 * time.Minute)), End: timePointer(old.Add(90 * time.Minute))}, admin, false},
		{"unknown user", UsageFilters{Scope: "admin", UnknownUser: true}, admin, true},
		{"user and model", UsageFilters{Scope: "admin", UserID: &userID, Model: &model}, admin, false},
		{"source options wider", UsageFilters{Scope: "admin", Start: &old, End: &now, SourceKey: source}, admin, false},
		{"account cannot select other", UsageFilters{Scope: "admin", UserID: func() *int { v := 2; return &v }()}, member, true},
		{"admin account page remains personal", UsageFilters{Scope: "account"}, admin, true},
		{"empty range", UsageFilters{Scope: "admin", Start: timePointer(today.AddDate(0, 0, -5)), End: timePointer(today.AddDate(0, 0, -4))}, admin, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.usageDashboardResponse(ctx, tt.f, tt.user, tt.realtime, now)
			if err != nil {
				t.Fatal(err)
			}
			scoped, records, prices, users := dashboardBaseline(t, a, tt.f, tt.user)
			want := usageOverviewFromRecords(scoped, records, prices, users, accessScope(tt.user, tt.f.Scope).IsAdmin)
			want["options"], err = a.usageOptionsResponse(ctx, tt.user, usageOptionFilters(tt.f))
			if err != nil {
				t.Fatal(err)
			}
			dashboardJSONEqual(t, "overview", got["overview"], want)
			costGroup := "model"
			if accessScope(tt.user, tt.f.Scope).IsAdmin {
				costGroup = "user"
			}
			dashboardJSONEqual(t, "cost ranking", got["cost_ranking"], costRankingFromRecords(records, prices, costGroup, users))
			tf := tt.f
			end := today.AddDate(0, 0, 1)
			tf.Start, tf.End = &today, &end
			ts, tr, tp, _ := dashboardBaseline(t, a, tf, tt.user)
			dashboardJSONEqual(t, "today", got["today_trends"], trendPointsFromRecords(ts, tr, tp))
			ff := tt.f
			failure := true
			ff.Failed = &failure
			fs, fr, fp, _ := dashboardBaseline(t, a, ff, tt.user)
			dashboardJSONEqual(t, "failed summary", got["failed_summary"], usageSummaryFromRecords(fs, fr, fp))
			dashboardJSONEqual(t, "failed trends", got["failed_trends"], trendPointsFromRecords(fs, fr, fp))
			dashboardJSONEqual(t, "failed endpoints", got["failed_endpoints"], distributionsFromRecords(fr, fp)["endpoints"])
			if tt.realtime {
				rf := tt.f
				rf.Start, rf.End = timePointer(now.Add(-30*time.Minute)), &now
				rs, rr, rp, _ := dashboardBaseline(t, a, rf, tt.user)
				dashboardJSONEqual(t, "realtime", got["realtime_summary"], usageSummaryFromRecords(rs, rr, rp))
			} else if got["realtime_summary"] != nil {
				t.Fatal("unexpected realtime result")
			}
		})
	}
}
func timePointer(v time.Time) *time.Time { return &v }

func TestUsageStatisticsProjectionKeepsPricingButNotTelemetry(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today := snapshotMidnight(time.Now())
	end := today.AddDate(0, 0, 1)
	if _, err := a.rt.DB.Exec(`UPDATE model_prices SET fast_enabled=1,fast_input_usd_per_million=7,fast_output_usd_per_million=11`); err != nil {
		t.Fatal(err)
	}
	for i, provider := range []string{"openai", "codex"} {
		raw, _ := json.Marshal(map[string]any{"request_id": fmt.Sprint(i), "api_key": "sk-snapshot-one", "provider": provider, "model": "snapshot-model", "timestamp": today.Add(time.Hour).Format(time.RFC3339), "input_tokens": 100, "output_tokens": 10, "response_service_tier": "default", "request_service_tier": "priority", "extra": "large private telemetry"})
		saveSnapshotMessage(t, a, raw)
	}
	f := UsageFilters{Start: &today, End: &end}
	full, err := a.filteredUsageRecords(ctx, f, "timestamp,id")
	if err != nil {
		t.Fatal(err)
	}
	small, err := a.statisticsUsageRecords(ctx, f, "timestamp ASC")
	if err != nil {
		t.Fatal(err)
	}
	prices, err := a.deps.Pricing.PriceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range small {
		if strings.Contains(r.RawJSON, "private telemetry") {
			t.Fatal("unneeded raw telemetry loaded")
		}
		if !reflect.DeepEqual(r.ServiceTier, full[i].ServiceTier) {
			t.Fatal("tier precedence changed")
		}
		got, missing := pricing.RecordCost(r, prices)
		want, wMissing := pricing.RecordCost(full[i], prices)
		if got != want || missing != wMissing {
			t.Fatal("pricing changed")
		}
	}
}

func TestUsageSourceOptionsCompactProjectionRetainsMaskPreference(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today := snapshotMidnight(time.Now())
	for i, auth := range []string{"oauth", "api_key"} {
		raw, _ := json.Marshal(map[string]any{"request_id": fmt.Sprint("source-", i), "api_key": "sk-snapshot-one", "provider": "openai", "timestamp": today.Add(time.Hour).Format(time.RFC3339), "source": "private-account-identifier", "auth_type": auth, "extra": strings.Repeat("irrelevant", 1000)})
		saveSnapshotMessage(t, a, raw)
	}
	options, err := a.usageOptionsResponse(ctx, &core.AuthUser{ID: 1, Username: "snapshot-member", IsAdmin: true}, usageOptionFilters(UsageFilters{Scope: "admin"}))
	if err != nil {
		t.Fatal(err)
	}
	sources := options["sources"].([]map[string]string)
	if len(sources) != 1 || sources[0]["label"] == "private-account-identifier" {
		t.Fatalf("mask preference lost: %+v", sources)
	}
	// Exercise the public handler as well; the dashboard response is JSON safe.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/usage/dashboard?realtime=true", nil)
	if err := a.usageDashboard(w, r, UsageFilters{Scope: "admin"}, &core.AuthUser{ID: 1, Username: "snapshot-member", IsAdmin: true}); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("invalid dashboard response %d", w.Code)
	}
}

func normalizeDashboardRankings(v any) {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["group_by"]; ok {
			if items, ok := x["items"].([]any); ok {
				sort.Slice(items, func(i, j int) bool {
					return fmt.Sprint(items[i].(map[string]any)["key"]) < fmt.Sprint(items[j].(map[string]any)["key"])
				})
			}
		}
		for _, child := range x {
			normalizeDashboardRankings(child)
		}
	case []any:
		for _, child := range x {
			normalizeDashboardRankings(child)
		}
	}
}

func TestCostRankingSortsAllGroupsBeforeLimit(t *testing.T) {
	t.Parallel()
	provider := "openai"
	records := make([]core.UsageRecord, 0, 26)
	for i := 0; i < 26; i++ {
		name := fmt.Sprintf("item-%02d", i)
		cost, tokens := 1.0, 1_000_000+i
		if i == 25 {
			cost, tokens = 100, 1
		}
		records = append(records, core.UsageRecord{Provider: &provider, Model: &name, UsageUsername: &name, TotalTokens: tokens, FrozenCostUSD: &cost})
	}
	for _, group := range []string{"model", "user"} {
		costRanking := costRankingFromRecords(records, nil, group, nil)
		items := costRanking["items"].([]map[string]any)
		if len(items) != 20 || !strings.HasSuffix(items[0]["key"].(string), "item-25") || items[0]["estimated_cost_usd"] != 100.0 {
			t.Fatalf("%s cost ranking omitted low-token/high-cost group: %+v", group, items)
		}
		tokenItems := rankingFromRecords(records, nil, group, nil)["items"].([]map[string]any)
		for _, item := range tokenItems {
			if strings.HasSuffix(item["key"].(string), "item-25") {
				t.Fatal("existing Token ranking order changed")
			}
		}
	}
}

func TestCostRankingCombinesLiveAndFrozenSnapshotCosts(t *testing.T) {
	t.Parallel()
	provider, model, username := "openai", "priced-model", "member"
	frozen := 7.25
	records := []core.UsageRecord{
		{Provider: &provider, Model: &model, UsageUsername: &username, InputTokens: 1_000_000, TotalTokens: 1_000_000},
		{Provider: &provider, Model: &model, UsageUsername: &username, Snapshot: true, RecordCount: 50, FrozenCostUSD: &frozen},
	}
	prices := map[[2]string]pricing.ModelPrice{pricing.PriceKey(provider, model): {Provider: provider, Model: model, InputUSDPerMillion: 3}}
	for _, group := range []string{"model", "user"} {
		items := costRankingFromRecords(records, prices, group, nil)["items"].([]map[string]any)
		if len(items) != 1 || items[0]["estimated_cost_usd"] != 10.25 || items[0]["records"] != 51 {
			t.Fatalf("%s ranking must combine live estimate and frozen cost: %+v", group, items)
		}
	}
}
