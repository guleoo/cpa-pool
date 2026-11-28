package app

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestInspectionSchedulerDynamicIntervalAndPeakDecay(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	s := newInspectionSchedule()
	now := float64(1_700_000_000)

	// Idle first sample without prior activity -> backs off to max interval (600s).
	if err := s.Sample(now, 50, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, 0); err != nil {
		t.Fatal(err)
	}
	if got := s.Due - now; math.Abs(got-600) > 0.01 {
		t.Fatalf("idle interval = %.2f, want 600", got)
	}

	// Activity arrives at now+30 -> wakes up quickly (min interval).
	tAct := now + 30
	if err := s.Activity(tAct, lim); err != nil {
		t.Fatal(err)
	}
	if s.Due > tAct+30.01 {
		t.Fatalf("resumed activity due = %.2f, want <= %.2f", s.Due, tAct+30)
	}

	// Sample 2 at now+60: 5h dropped 10% (50 -> 40) over 60s => rate = 1/6 %/s (10 %/min), gap = 35%.
	// alpha = 0.25 + 0.5*1 = 0.75 => 0.75 * 35 / (10/60) = 157.5s, well below 600s.
	t2 := now + 60
	if err := s.Sample(t2, 40, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	iv, err := s.PredictedInterval(t2, lim)
	if err != nil {
		t.Fatal(err)
	}
	if iv < 30 || iv >= 600 {
		t.Fatalf("active predicted interval = %.2f, want in [30, 600)", iv)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("expected positive five-hour peak rate, got %.6f", s.FivePeak)
	}

	// Verify 600s half-life peak decay when consumption slows down.
	peakBefore := s.FivePeak
	t3 := t2 + 600
	if err := s.Sample(t3, 40, 80, int64(now)+18000, int64(now)+604800, false, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.FivePeak-peakBefore*0.5) > 0.001 {
		t.Fatalf("peak decay after 600s = %.6f, want ~%.6f", s.FivePeak, peakBefore*0.5)
	}

	// Verify disabled credential schedules at reset_at and caps stale-reset retries at 2.
	resetAt := int64(t3) + 120
	if err := s.Sample(t3, 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt)) > 0.01 {
		t.Fatalf("disabled due = %.2f, want reset_at %d", s.Due, resetAt)
	}
	// Retry 1 (staleResetObservations = 1) -> min_interval (30s)
	if err := s.Sample(float64(resetAt), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+30)) > 0.01 {
		t.Fatalf("stale retry 1 due = %.2f, want %d", s.Due, resetAt+30)
	}
	// Retry 2 (staleResetObservations = 2) -> min_interval (30s)
	if err := s.Sample(float64(resetAt+30), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+60)) > 0.01 {
		t.Fatalf("stale retry 2 due = %.2f, want %d", s.Due, resetAt+60)
	}
	// Retry 3 (staleResetObservations = 3) -> falls back to max_interval (600s)
	if err := s.Sample(float64(resetAt+60), 2, 80, resetAt, int64(now)+604800, true, 5, 5, lim, s.Generation()); err != nil {
		t.Fatal(err)
	}
	if math.Abs(s.Due-float64(resetAt+660)) > 0.01 {
		t.Fatalf("stale retry fallback due = %.2f, want %d", s.Due, resetAt+660)
	}
}

func TestInspectionSchedulerResetJitterPreservesBurnRate(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	s := newInspectionSchedule()
	now := float64(1_700_000_000)
	baseFiveReset := int64(now) + 18000
	baseWeekReset := int64(now) + 604800

	// Initial sample: 32% remaining, threshold 10%.
	if err := s.Sample(now, 32, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}

	// 10 minutes later: quota drops 32% -> 13% (~1.9%/min), while upstream reset_at jitters by +1s (and week by -1s).
	t1 := now + 600
	if err := s.Sample(t1, 13, 78, baseFiveReset+1, baseWeekReset-1, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("five_peak was cleared on +1s reset jitter: got %.6f", s.FivePeak)
	}
	if s.five.consumedAt != t1 {
		t.Fatalf("five consumedAt = %.2f, want %.2f", s.five.consumedAt, t1)
	}
	iv1 := s.Due - t1
	if iv1 >= 120 {
		t.Fatalf("next interval after 32%%->13%% with +1s jitter = %.2fs, want significantly shortened (<120s)", iv1)
	}

	// Follow-up sample: integer reading temporarily unchanged at 13%, reset jitters by -30s (at tolerance edge).
	// Peak must decay smoothly (not zero) and consumedAt evidence must remain preserved.
	t2 := t1 + 30
	if err := s.Sample(t2, 13, 78, baseFiveReset+1-30, baseWeekReset-1+30, false, 10, 10, lim, 0); err != nil {
		t.Fatal(err)
	}
	if s.FivePeak <= 0 {
		t.Fatalf("five_peak was cleared on -30s jitter at tolerance edge")
	}
	if s.five.consumedAt != t1 {
		t.Fatalf("five consumedAt cleared on flat reading with jitter: got %.2f, want %.2f", s.five.consumedAt, t1)
	}
	if iv2 := s.Due - t2; iv2 >= 120 {
		t.Fatalf("next interval after flat reading with jitter = %.2fs, want <120s", iv2)
	}
}

func TestInspectionSchedulerResetChangeBeyondToleranceOrUnknownResetsRate(t *testing.T) {
	lim := InspectionLimits{Minimum: 30, Maximum: 600}
	now := float64(1_700_000_000)
	baseFiveReset := int64(now) + 18000
	baseWeekReset := int64(now) + 604800

	for _, tc := range []struct {
		name      string
		nextReset int64
	}{
		{name: "jump_plus_31s", nextReset: baseFiveReset + 31},
		{name: "real_window_rollover", nextReset: baseFiveReset + 18000},
		{name: "unknown_zero", nextReset: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newInspectionSchedule()
			if err := s.Sample(now, 32, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			// Establish active burn rate first.
			t1 := now + 600
			if err := s.Sample(t1, 13, 80, baseFiveReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			if s.FivePeak <= 0 {
				t.Fatalf("expected positive five_peak before reset change")
			}

			// Reset jumps beyond tolerance or becomes unknown (0) -> must clear peak & fall back to max interval.
			t2 := t1 + 60
			if err := s.Sample(t2, 13, 80, tc.nextReset, baseWeekReset, false, 10, 10, lim, 0); err != nil {
				t.Fatal(err)
			}
			if s.FivePeak != 0 {
				t.Fatalf("five_peak = %.6f, want 0 after %s", s.FivePeak, tc.name)
			}
			if s.five.consumedAt != -1 {
				t.Fatalf("five consumedAt = %.2f, want -1 after %s", s.five.consumedAt, tc.name)
			}
			if got := s.Due - t2; math.Abs(got-lim.Maximum) > 0.01 {
				t.Fatalf("due interval = %.2f, want %.2f after %s", got, lim.Maximum, tc.name)
			}
		})
	}
}

func TestAccountInspectionDisableRecoverOwnershipAndHTTP(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())

	var mu sync.Mutex
	type mockAuth struct {
		ID          string
		AuthIndex   string
		Name        string
		Email       string
		Disabled    bool
		RuntimeOnly bool
		UpdatedAt   string
		FiveUsed    float64
		WeekUsed    float64
		FiveReset   int64
		WeekReset   int64
	}
	now := time.Now().Unix()
	auths := []*mockAuth{
		{
			ID: "id-1", AuthIndex: "idx-1", Name: "codex-a.json", Email: "a@example.com",
			Disabled: false, UpdatedAt: "2026-11-26T00:00:00Z",
			FiveUsed: 97, WeekUsed: 20, FiveReset: now + 3600, WeekReset: now + 86400,
		},
		{
			ID: "id-2", AuthIndex: "idx-2", Name: "codex-manual.json", Email: "manual@example.com",
			Disabled: true, UpdatedAt: "2026-11-26T00:00:00Z",
			FiveUsed: 10, WeekUsed: 10, FiveReset: now + 3600, WeekReset: now + 86400,
		},
		{
			ID: "id-3", AuthIndex: "idx-3", Name: "codex-shared.json", Email: "s1@example.com",
			Disabled: false, UpdatedAt: "2026-11-26T00:00:00Z",
			FiveUsed: 99, WeekUsed: 10, FiveReset: now + 3600, WeekReset: now + 86400,
		},
		{
			ID: "id-4", AuthIndex: "idx-4", Name: "codex-shared.json", Email: "s2@example.com",
			Disabled: false, UpdatedAt: "2026-11-26T00:00:00Z",
			FiveUsed: 99, WeekUsed: 10, FiveReset: now + 3600, WeekReset: now + 86400,
		},
	}
	findByIndex := func(idx string) *mockAuth {
		for _, a := range auths {
			if a.AuthIndex == idx {
				return a
			}
		}
		return nil
	}
	findByName := func(name string) *mockAuth {
		for _, a := range auths {
			if a.Name == name {
				return a
			}
		}
		return nil
	}

	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v0/management/auth-files":
			files := make([]map[string]any, 0, len(auths))
			for _, a := range auths {
				files = append(files, map[string]any{
					"id":           a.ID,
					"auth_index":   a.AuthIndex,
					"name":         a.Name,
					"provider":     "codex",
					"email":        a.Email,
					"account_id":   "acct-" + a.ID,
					"disabled":     a.Disabled,
					"runtime_only": a.RuntimeOnly,
					"updated_at":   a.UpdatedAt,
					"account_type": "plus",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
		case r.Method == http.MethodPost && r.URL.Path == "/v0/management/api-call":
			var body struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			target := findByIndex(body.AuthIndex)
			if target == nil {
				http.NotFound(w, r)
				return
			}
			payload, _ := json.Marshal(map[string]any{
				"rate_limit": map[string]any{
					"primary_window": map[string]any{
						"used_percent":         target.FiveUsed,
						"reset_at":             target.FiveReset,
						"limit_window_seconds": 18000,
					},
					"secondary_window": map[string]any{
						"used_percent":         target.WeekUsed,
						"reset_at":             target.WeekReset,
						"limit_window_seconds": 604800,
					},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body":        string(payload),
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v0/management/auth-files/status":
			var body struct {
				Name      string `json:"name"`
				AuthIndex string `json:"auth_index"`
				Disabled  bool   `json:"disabled"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			target := findByName(body.Name)
			if target == nil && body.AuthIndex != "" {
				target = findByIndex(body.AuthIndex)
			}
			if target == nil {
				for _, a := range auths {
					if a.ID == body.Name {
						target = a
						break
					}
				}
			}
			if target == nil {
				http.NotFound(w, r)
				return
			}
			target.Disabled = body.Disabled
			target.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer cpa.Close()

	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	handler := app.Routes()
	adminCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "admin-password", "nickname": "Admin",
	}, nil, nil)

	// Configure CPA URL + management key via /api/settings.
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings", map[string]any{
		"cliaproxy_url":  cpa.URL,
		"management_key": "mgmt-secret",
	}, adminCookies, nil)

	ctx := context.Background()
	runner := app.ensureInspectionRunner(ctx)
	cfg := defaultInspectionConfig()
	cfg.Enabled = true
	cfg.FiveHour = 5
	cfg.Weekly = 5
	if _, err := runner.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Cycle 1: idx-1 (5h remaining 3% <= 5%) must be disabled & owned;
	// idx-2 (manually disabled) must NOT be re-enabled;
	// idx-3 & idx-4 (shared filename) must be skipped safely.
	runner.Scan(ctx, true)

	mu.Lock()
	idx1Disabled := auths[0].Disabled
	idx2Disabled := auths[1].Disabled
	idx3Disabled := auths[2].Disabled
	mu.Unlock()

	if !idx1Disabled {
		t.Fatal("expected idx-1 to be auto-disabled at 3% remaining")
	}
	if !idx2Disabled {
		t.Fatal("expected manually disabled idx-2 to remain disabled")
	}
	if idx3Disabled {
		t.Fatal("expected shared-file idx-3 to be skipped, not disabled")
	}

	state := runner.State(ctx)
	rowMap := map[string]InspectionRow{}
	for _, r := range state.Rows {
		rowMap[r.Identity.AuthIndex] = r
	}
	if !rowMap["idx-1"].Owned || rowMap["idx-1"].Status != "自动禁用" {
		t.Fatalf("idx-1 row = %+v, want owned + 自动禁用", rowMap["idx-1"])
	}
	if rowMap["idx-2"].Owned {
		t.Fatalf("idx-2 should not be owned")
	}
	if rowMap["idx-3"].Status != "未确认" {
		t.Fatalf("idx-3 status = %q, want 未确认", rowMap["idx-3"].Status)
	}

	// Verify Codex official windows were also shared with pool_resource_windows.
	_, windows, err := app.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) == 0 {
		t.Fatal("expected pool_resource_windows to be populated from inspection")
	}

	// Cycle 2: idx-1 quota recovers to 90% remaining on 5h and 80% on 7d -> must auto-recover & release ownership.
	mu.Lock()
	auths[0].FiveUsed = 10
	auths[0].WeekUsed = 20
	mu.Unlock()

	runner.Scan(ctx, true)

	mu.Lock()
	idx1DisabledAfter := auths[0].Disabled
	mu.Unlock()
	if idx1DisabledAfter {
		t.Fatal("expected idx-1 to auto-recover once both windows > threshold")
	}
	state2 := runner.State(ctx)
	for _, r := range state2.Rows {
		if r.Identity.AuthIndex == "idx-1" && r.Owned {
			t.Fatal("expected ownership cleared after recovery")
		}
	}

	// HTTP endpoint test: admin succeeds, non-admin forbidden.
	req := httptest.NewRequest(http.MethodGet, "/api/account-inspection/state", nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/account-inspection/state = %d body=%s", rec.Code, rec.Body.String())
	}

	// Non-admin user check.
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{
		"username": "member", "password": "member-password", "nickname": "Member", "is_admin": false,
	}, adminCookies, nil)
	memberCookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{
		"username": "member", "password": "member-password",
	}, nil, nil)

	req = httptest.NewRequest(http.MethodPut, "/api/account-inspection/settings", bytes.NewBufferString(`{"enabled":true}`))
	for _, c := range memberCookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin PUT /api/account-inspection/settings = %d, want 403", rec.Code)
	}
}
