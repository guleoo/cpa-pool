package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"cpa-pool/backend/internal/app/inspection"
)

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
		{
			ID: "id-5", AuthIndex: "idx-5", Name: "codex-weekly-only.json", Email: "weekly@example.com",
			UpdatedAt: "2026-11-26T00:00:00Z", WeekUsed: 92, WeekReset: now + 86400,
		},
		{
			ID: "id-6", AuthIndex: "idx-6", Name: "codex-weekly-low.json", Email: "weekly-low@example.com",
			UpdatedAt: "2026-11-26T00:00:00Z", WeekUsed: 97, WeekReset: now + 86400,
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
			limits := map[string]any{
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
			}
			if target.AuthIndex == "idx-5" || target.AuthIndex == "idx-6" {
				limits["primary_window"] = limits["secondary_window"]
				delete(limits, "secondary_window")
			}
			payload, _ := json.Marshal(map[string]any{"rate_limit": limits})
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
	cfg := inspection.DefaultConfig()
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

	partial := rowMap["idx-5"]
	if partial.Weekly == nil || *partial.Weekly != 8 || partial.WeeklyReset != now+86400 ||
		partial.FiveHour != nil || partial.Owned || partial.Disabled || partial.Status != "可用" {
		t.Fatalf("weekly-only credential above its threshold should be judged available: %+v", partial)
	}
	// A credential without a 5h window is still guarded by the windows it has.
	weeklyLow := rowMap["idx-6"]
	if weeklyLow.FiveHour != nil || !weeklyLow.Owned || !weeklyLow.Disabled || weeklyLow.Status != "自动禁用" {
		t.Fatalf("weekly-only credential below its threshold should be disabled: %+v", weeklyLow)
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
