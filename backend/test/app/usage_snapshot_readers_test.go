package apptest

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestSnapshotRefreshKeepsDetailsAndEveryReaderCountsOnce(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today := snapshotMidnight(time.Now())
	now := today.Add(12 * time.Hour)
	old := today.AddDate(0, 0, -20).Add(time.Hour)
	saveSnapshotMessage(t, a, snapshotMessage("reader-archived", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false))
	if err := a.archiveUsage(ctx, now); err != nil {
		t.Fatal(err)
	}
	yesterday := today.AddDate(0, 0, -1)
	for _, entry := range []struct {
		id, key string
		at      time.Time
	}{
		{"reader-known", "sk-snapshot-one", yesterday.Add(time.Hour)},
		{"reader-unknown", "sk-unknown-reader", yesterday.Add(2 * time.Hour)},
		{"reader-today", "sk-snapshot-one", today.Add(time.Hour)},
	} {
		saveSnapshotMessage(t, a, snapshotMessage(entry.id, entry.key, "openai", entry.at.Format(time.RFC3339), false))
	}
	start, end := snapshotMidnight(old), today.AddDate(0, 0, 1)
	filters := UsageFilters{Scope: "admin", Start: &start, End: &end}
	admin := &AuthUser{ID: 1, Username: "snapshot-member", IsAdmin: true}
	check := func(count, details, member int, cost float64) {
		t.Helper()
		result, err := a.usageDashboardResponse(ctx, filters, admin, true, now)
		if err != nil {
			t.Fatal(err)
		}
		summary := result["overview"].(map[string]any)["summary"].(map[string]any)
		if summary["total_records"] != count || math.Abs(summary["estimated_cost_usd"].(float64)-cost) > 1e-8 {
			t.Fatalf("dashboard summary %+v", summary)
		}
		rows, err := a.pagedUsageRecords(ctx, filters, 1, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != details {
			t.Fatalf("detail list %d want %d", len(rows), details)
		}
		prices, err := a.priceMap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ds, err := a.filteredUsageSummary(ctx, filters, prices)
		if err != nil {
			t.Fatal(err)
		}
		if ds["total_records"] != count || math.Abs(ds["estimated_cost_usd"].(float64)-cost) > 1e-8 {
			t.Fatalf("detail summary %+v", ds)
		}
		users, err := a.streamUserUsageSummaries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if users["snapshot-member"].Records != member {
			t.Fatalf("user count %+v", users)
		}
		history, err := a.unboundAPIKeyHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if history[hashAPIKey("sk-snapshot-one")].Requests != int64(member) || history[hashAPIKey("sk-unknown-reader")].Requests != int64(count-member) {
			t.Fatalf("key history %+v", history)
		}
	}
	check(4, 3, 3, .00088)
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	check(4, 3, 3, .00088)
	var covered int
	if err := a.db.QueryRow(`SELECT count(*) FROM usage_records WHERE snapshot_covered=1`).Scan(&covered); err != nil || covered != 2 {
		t.Fatalf("covered=%d err=%v", covered, err)
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=5`); err != nil {
		t.Fatal(err)
	}
	// Frozen history is unchanged until an explicit refresh. Today's live cost changes.
	check(4, 3, 3, .00118)
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	check(4, 3, 3, .00178)
	if _, err := a.refreshUsageSnapshots(ctx, now); err != nil {
		t.Fatal(err)
	}
	check(4, 3, 3, .00178)
	// A late call updates an already snapshotted day without waiting for 02:00.
	raw := snapshotMessage("reader-late", "sk-unknown-reader", "openai", yesterday.Add(3*time.Hour).Format(time.RFC3339), false)
	saveSnapshotMessage(t, a, raw)
	if _, created, err := a.saveUsageMessage(ctx, raw); err != nil || created {
		t.Fatalf("late duplicate created=%v err=%v", created, err)
	}
	check(5, 4, 3, .0023)
	// Purging covered details only transfers audit/credential accounting. No usage is counted again.
	if err := a.archiveUsage(ctx, now.AddDate(0, 0, 10)); err != nil {
		t.Fatal(err)
	}
	check(5, 0, 3, .0023)
}

func TestRefreshSnapshotsEndpointRequiresAdminAndKeepsTodayLive(t *testing.T) {
	t.Parallel()
	a, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{}) })
	today := snapshotMidnight(time.Now())
	for i, at := range []time.Time{today.AddDate(0, 0, -1).Add(time.Hour), today.Add(time.Hour)} {
		raw, _ := json.Marshal(map[string]any{"timestamp": at.Format(time.RFC3339), "request_id": i, "api_key": "unbound", "model": "model", "input_tokens": 100})
		saveSnapshotMessage(t, a, raw)
	}
	path := "/api/usage/snapshots/refresh"
	if response := credentialRecorder(handler, path, nil, nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d", response.Code)
	}
	if response := credentialRecorder(handler, path, nil, cookies); response.Code != 200 {
		t.Fatalf("admin %d %s", response.Code, response.Body.String())
	}
	var covered, todayCovered, details int
	a.db.QueryRow(`SELECT count(*) FROM usage_records`).Scan(&details)
	a.db.QueryRow(`SELECT count(*) FROM usage_records WHERE snapshot_covered=1`).Scan(&covered)
	a.db.QueryRow(`SELECT count(*) FROM usage_records WHERE timestamp>=? AND snapshot_covered=1`, dbTime(today)).Scan(&todayCovered)
	if details != 2 || covered != 1 || todayCovered != 0 {
		t.Fatalf("details %d covered %d today %d", details, covered, todayCovered)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "password": "test-password", "nickname": "Member", "is_admin": false}, cookies, nil)
	memberCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "test-password"}, nil, nil)
	if response := credentialRecorder(handler, path, nil, memberCookies); response.Code != http.StatusForbidden {
		t.Fatalf("member %d", response.Code)
	}
}
