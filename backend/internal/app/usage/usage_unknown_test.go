package usage

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnknownUsageFiltersPaginationSummarySnapshotsAndScope(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	// Two different unbound keys and one owned key in both retained and archived data.
	for _, day := range []string{"2026-11-01", "2026-11-17"} {
		for _, key := range []string{"sk-unknown-a", "sk-unknown-b", "sk-snapshot-one"} {
			saveSnapshotMessage(t, a, snapshotMessage(day+key, key, "openai", day+"T12:00:00+08:00", false))
		}
	}
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	// Include the historic display label and whitespace variants as unknown.
	if _, err := a.rt.DB.Exec(`UPDATE usage_records SET usage_username='未绑定',api_key_description='  ' WHERE api_key_hash=?`, core.HashAPIKey("sk-unknown-b")); err != nil {
		t.Fatal(err)
	}
	admin := core.AuthUser{ID: 1, Username: "snapshot-member", IsAdmin: true}
	member := core.AuthUser{ID: 1, Username: "snapshot-member"}
	read := func(query string, user core.AuthUser, wantTotal, wantSummary int) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/usage/records?start=2026-11-01&end=2026-11-18&page_size=1&"+query, nil)
		filters, err := parseUsageFilters(req)
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		if err = a.usageRecords(out, req, filters, &user); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Total   int
			Items   []map[string]any
			Summary struct {
				TotalRecords int `json:"total_records"`
			}
		}
		if err = json.Unmarshal(out.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		expectedPage := 0
		if wantTotal > 0 {
			expectedPage = 1
		}
		if got.Total != wantTotal || got.Summary.TotalRecords != wantSummary || len(got.Items) != expectedPage {
			t.Fatalf("%s: %s", query, out.Body.String())
		}
	}
	read("unknown_user=true", admin, 2, 4)
	read("unknown_key=true", admin, 2, 4)
	read("unknown_user=true&unknown_key=true&page=2", admin, 2, 4)
	read("api_key_hash="+core.HashAPIKey("sk-unknown-a"), admin, 1, 2)
	read("unknown_user=true&user_id=1", admin, 0, 0)
	read("unknown_user=true", member, 0, 0)
	read("api_key_hash="+core.HashAPIKey("sk-unknown-a"), member, 0, 0)
	read("unknown_user=false&unknown_key=false", member, 1, 2)
	for _, query := range []string{"unknown_user=true", "unknown_key=true", "unknown_user=true&unknown_key=true", "api_key_hash=" + core.HashAPIKey("sk-unknown-a")} {
		req := httptest.NewRequest("GET", "/api/usage/summary?"+query, nil)
		filters, err := parseUsageFilters(req)
		if err != nil {
			t.Fatal(err)
		}
		records, err := a.statisticsUsageRecords(ctx, filters, "")
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, record := range records {
			count += usageRecordCount(record)
		}
		want := 4
		if strings.Contains(query, "api_key_hash") {
			want = 2
		}
		if count != want {
			t.Fatalf("snapshots+details %s: got%d want%d", query, count, want)
		}
	}
}

func TestUnknownUsageFiltersValidateInput(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"unknown_user=maybe", "unknown_key=nope", "api_key_hash=not-a-hash", "api_key_hash=" + strings.Repeat("z", 64)} {
		if _, err := parseUsageFilters(httptest.NewRequest("GET", "/?"+query, nil)); err == nil {
			t.Fatalf("accepted invalid %s", query)
		}
	}
	hash := strings.ToUpper(core.HashAPIKey("key"))
	f, err := parseUsageFilters(httptest.NewRequest("GET", "/?api_key_hash="+hash, nil))
	if err != nil || f.APIKeyHash == nil || *f.APIKeyHash != strings.ToLower(hash) {
		t.Fatalf("normalized filter=%+v err=%v", f, err)
	}
}
