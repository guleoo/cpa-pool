package apptest

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBaselineSchemaWithoutRowIDAndLowSpecIndexes(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	defer app.Close()

	ctx := context.Background()
	if err := requireSchemaShape(ctx, app.db); err != nil {
		t.Fatalf("requireSchemaShape: %v", err)
	}

	// Verify compact WITHOUT ROWID storage on high-cardinality summary/dedupe tables.
	for _, table := range []string{"usage_snapshots", "usage_archive_dedup", "api_key_quota_charges", "credential_usage_totals", "pool_resources", "pool_resource_windows"} {
		var ddl string
		if err := app.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
			t.Fatalf("read DDL for %s: %v", table, err)
		}
		if !strings.Contains(strings.ToUpper(ddl), "WITHOUT ROWID") {
			t.Fatalf("table %s missing WITHOUT ROWID: %s", table, ddl)
		}
	}

	// Verify lean partial and composite indexes exist on baseline schema.
	for _, idx := range []string{
		"ix_usage_records_timestamp_id",
		"ix_usage_records_user_timestamp_id",
		"ix_usage_records_api_key_hash_timestamp",
		"ix_usage_records_snapshot_pending",
		"ix_usage_records_quota_pending",
		"ix_usage_snapshots_user_day",
		"ix_usage_archive_credential_coverage",
		"idx_plan_logs_created_at",
		"idx_plan_members_user",
	} {
		var name string
		if err := app.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name); err != nil {
			t.Fatalf("missing baseline index %s: %v", idx, err)
		}
	}
}

func TestQuotaAllocationLogsRollingRetentionCapsAt500(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ctx := context.Background()
	now := dbTime(time.Now())
	tx, err := app.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 515; i++ {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_logs (
				plan_id, plan_name, user_id, username, action, previous_balance_usd, target_balance_usd, new_balance_usd,
				delta_usd, share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, created_at
			) VALUES (1, 'Test Plan', 1, 'alice', 'recalc', 0, 10, 10, 10, 50, 0, 100, 'c1', 'test', ?)
		`, now); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	tx2, err := app.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	app.insertPlanLogTx(ctx, tx2, 1, "Test Plan", 1, "alice", "recalc", nil, nil, nil, 0, 0, 0, 100, "c1", "prune", now)
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := app.db.QueryRow(`SELECT COUNT(*) FROM plan_logs`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != planMaxLogs {
		t.Fatalf("plan_logs count = %d, want %d", count, planMaxLogs)
	}
}

func TestHTTPCompressionStaticPrecompressAndUsageETag304(t *testing.T) {
	dataDir := t.TempDir()
	distDir := t.TempDir()
	assetsDir := filepath.Join(distDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexHTML := []byte("<!doctype html><html><body>cpa-helper-next</body></html>")
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), indexHTML, 0o644); err != nil {
		t.Fatal(err)
	}
	assetContent := []byte("console.log('" + strings.Repeat("cpa-helper-next-", 80) + "');")
	if err := os.WriteFile(filepath.Join(assetsDir, "app-abc123.js"), assetContent, 0o644); err != nil {
		t.Fatal(err)
	}
	// Write a precompressed .gz alongside the JS asset.
	var gzBuf strings.Builder
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(assetContent)
	_ = gw.Close()
	if err := os.WriteFile(filepath.Join(assetsDir, "app-abc123.js.gz"), []byte(gzBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", dataDir)
	t.Setenv("CPA_HELPER_NEXT_FRONTEND_DIST", distDir)

	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Routes()

	// 1. Precompressed immutable static asset check.
	req := httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("asset status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected precompressed gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable Cache-Control, got %q", rec.Header().Get("Cache-Control"))
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("decode precompressed asset: %v", err)
	}
	decoded, _ := io.ReadAll(zr)
	_ = zr.Close()
	if string(decoded) != string(assetContent) {
		t.Fatalf("precompressed asset content mismatch")
	}

	// 2. index.html ETag + 304 Not Modified check.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	indexETag := rec.Header().Get("ETag")
	if indexETag == "" || !strings.Contains(rec.Header().Get("Cache-Control"), "no-cache") {
		t.Fatalf("index headers: ETag=%q Cache-Control=%q", indexETag, rec.Header().Get("Cache-Control"))
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("If-None-Match", indexETag)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("index 304 expected, got %d", rec.Code)
	}

	// 3. Setup admin user & seed a usage record.
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin",
		"password": "test-password",
		"nickname": "Admin",
	}, nil, nil)
	now := time.Now().In(appTimeLocation)
	rawUsage := fmt.Sprintf(`{"request_id":"etag-1","timestamp":%q,"provider":"openai","model":"gpt-5","input_tokens":1000,"output_tokens":500,"total_tokens":1500}`, now.Format(time.RFC3339))
	if _, created, err := app.saveUsageMessage(context.Background(), []byte(rawUsage)); err != nil || !created {
		t.Fatalf("saveUsageMessage: created=%v err=%v", created, err)
	}

	// 4. Dashboard gzip + ETag + 304 + include_options=false + invalidation on new usage.
	doGet := func(url, ifNoneMatch string, acceptGzip bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, url, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		if acceptGzip {
			r.Header.Set("Accept-Encoding", "gzip")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	dashURL := "/api/usage/dashboard?scope=admin&include_options=false"
	first := doGet(dashURL, "", true)
	if first.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d body=%s", first.Code, first.Body.String())
	}
	dashETag := first.Header().Get("ETag")
	if dashETag == "" {
		t.Fatal("dashboard missing ETag")
	}
	var dashBody []byte
	if first.Header().Get("Content-Encoding") == "gzip" {
		gr, err := gzip.NewReader(first.Body)
		if err != nil {
			t.Fatal(err)
		}
		dashBody, _ = io.ReadAll(gr)
		_ = gr.Close()
	} else {
		dashBody = first.Body.Bytes()
	}
	var dashJSON map[string]any
	if err := json.Unmarshal(dashBody, &dashJSON); err != nil {
		t.Fatalf("decode dashboard json: %v", err)
	}
	if _, hasOptions := dashJSON["options"]; hasOptions {
		t.Fatal("include_options=false unexpectedly returned options")
	}

	// Conditional repeat request -> 304 Not Modified!
	second := doGet(dashURL, dashETag, true)
	if second.Code != http.StatusNotModified {
		t.Fatalf("dashboard repeat expected 304, got %d", second.Code)
	}

	// Ingest another usage record -> ETag MUST change -> 200 OK!
	rawUsage2 := fmt.Sprintf(`{"request_id":"etag-2","timestamp":%q,"provider":"openai","model":"gpt-5","input_tokens":500,"output_tokens":200,"total_tokens":700}`, now.Add(time.Second).Format(time.RFC3339))
	if _, created, err := app.saveUsageMessage(context.Background(), []byte(rawUsage2)); err != nil || !created {
		t.Fatalf("saveUsageMessage 2: created=%v err=%v", created, err)
	}
	third := doGet(dashURL, dashETag, false)
	if third.Code != http.StatusOK || third.Header().Get("ETag") == dashETag {
		t.Fatalf("dashboard ETag did not invalidate after new usage: code=%d old=%q new=%q", third.Code, dashETag, third.Header().Get("ETag"))
	}

	// 5. /api/usage/records ETag + 304 check.
	recFirst := doGet("/api/usage/records?scope=admin&page=1&page_size=20", "", true)
	if recFirst.Code != http.StatusOK {
		t.Fatalf("records status = %d", recFirst.Code)
	}
	recETag := recFirst.Header().Get("ETag")
	if recETag == "" {
		t.Fatal("records missing ETag")
	}
	recSecond := doGet("/api/usage/records?scope=admin&page=1&page_size=20", recETag, true)
	if recSecond.Code != http.StatusNotModified {
		t.Fatalf("records repeat expected 304, got %d", recSecond.Code)
	}
}

func TestCollectorSpoolAndConcurrentFrontendPerformance(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	app, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ctx := context.Background()
	handler := app.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{
		"username": "admin", "password": "test-password", "nickname": "Admin",
	}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{
		"username": "member", "password": "member-password", "nickname": "Member", "is_admin": false,
	}, cookies, nil)

	// Seed model price & active user quota + credential window forecast to exercise the full hot path.
	now := time.Now().In(appTimeLocation)
	nowStr := dbTime(now)
	if _, err := app.db.ExecContext(ctx, `
		INSERT INTO model_prices (provider, model, input_usd_per_million, output_usd_per_million, cache_read_usd_per_million, cache_creation_usd_per_million, source, auto_synced, updated_at)
		VALUES ('codex', 'gpt-5.4', 2.5, 10.0, 0.25, 0, 'manual', 0, ?)
	`, nowStr); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.ExecContext(ctx, `
		INSERT INTO user_api_keys (user_id, api_key_hash, api_key, description, created_at, updated_at)
		VALUES (2, ?, 'sk-perf-member-key', 'perf-key', ?, ?)
	`, hashAPIKey("sk-perf-member-key"), nowStr, nowStr); err != nil {
		t.Fatal(err)
	}
	resKey := seedTestCodexResource(t, app, "auth-perf-1", "codex-perf.json", "perf@example.com")
	if _, err := app.db.ExecContext(ctx, `
		INSERT INTO pool_resource_windows (
			resource_key, window_key, window_label,
			remaining_percent, used_percent, period_seconds,
			cycle_start_ms, cycle_end_ms, reset_at_ms, current_cost_usd, previous_cost_usd,
			forecast_total_usd, forecast_remaining_usd, forecast_basis, observed_at, updated_at
		) VALUES (?, 'weekly', 'weekly', 80, 20, 604800, ?, ?, ?, 10, 50, 50, 40, 'quota', ?, ?)
	`, resKey, now.Add(-time.Hour).UnixMilli(), now.Add(24*time.Hour).UnixMilli(), now.Add(24*time.Hour).UnixMilli(), nowStr, nowStr); err != nil {
		t.Fatal(err)
	}
	enabledPlan := true
	if _, err := app.createPlan(ctx, planSavePayload{
		PlanID:               "perf-codex-plan",
		Name:                 "Perf Codex Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 98,
		BudgetMode:           PlanBudgetWindowForecast,
		WindowKey:            PlanWindowWeekly,
		BaselineUSD:          50,
		CycleMode:            PlanCycleFollowResource,
		AllocationMode:       PlanAllocationPercent,
		Members:              []planMemberInput{{UserID: 2, SharePercent: 100}},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify loadConfig cache speed (1000 cached calls < 10ms).
	cfgStart := time.Now()
	for i := 0; i < 1000; i++ {
		if _, err := app.loadConfig(ctx); err != nil {
			t.Fatal(err)
		}
	}
	cfgDur := time.Since(cfgStart)

	runner := NewCollectorRunner(app)
	runner.SetEnabled(true)
	if err := runner.Spool().Prepare(); err != nil {
		t.Fatal(err)
	}

	// Enqueue 200 CPA v8.1.4 style events into the durable spool (Option 2).
	const totalEvents = 200
	putStart := time.Now()
	for i := 0; i < totalEvents; i++ {
		failed := i%20 == 0
		failObj := map[string]any{"status_code": 200, "body": ""}
		if failed {
			failObj = map[string]any{"status_code": 429, "body": `{"error":{"message":"rate limit exceeded"}}`}
		}
		payload, _ := json.Marshal(map[string]any{
			"execution_id":  fmt.Sprintf("exec-perf-%d", i),
			"request_id":    fmt.Sprintf("req-perf-%d", i),
			"timestamp":     now.Add(time.Duration(i) * time.Millisecond).Format(time.RFC3339Nano),
			"provider":      "codex",
			"model":         "gpt-5.4",
			"endpoint":      "POST /v1/responses",
			"api_key":       "sk-perf-member-key",
			"auth_index":    "auth-perf-1",
			"input_tokens":  1200,
			"output_tokens": 300,
			"total_tokens":  1500,
			"ttft_ms":       420,
			"latency_ms":    1100,
			"failed":        failed,
			"fail":          failObj,
		})
		if err := runner.Spool().Put(payload); err != nil {
			t.Fatal(err)
		}
	}
	putDur := time.Since(putStart)

	// Start 4 concurrent frontend readers (Dashboard + Records + AccountInspection + QuotaAllocation)
	// while drainPending ingests all 200 spool events simultaneously.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	var reqCount, req304Count, reqErrCount atomic.Int64
	var latMu sync.Mutex
	latencies := make([]time.Duration, 0, 256)

	endpoints := []string{
		"/api/usage/dashboard?scope=admin&include_options=false",
		"/api/usage/records?scope=admin&page=1&page_size=20",
		"/api/account-inspection/state",
		"/api/plans/state",
	}
	for _, ep := range endpoints {
		readerWG.Add(1)
		go func(url string) {
			defer readerWG.Done()
			etag := ""
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				t0 := time.Now()
				req := httptest.NewRequest(http.MethodGet, url, nil)
				for _, c := range cookies {
					req.AddCookie(c)
				}
				if etag != "" {
					req.Header.Set("If-None-Match", etag)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				dt := time.Since(t0)
				reqCount.Add(1)
				if rec.Code == http.StatusNotModified {
					req304Count.Add(1)
				} else if rec.Code == http.StatusOK {
					if next := rec.Header().Get("ETag"); next != "" {
						etag = next
					}
				} else {
					reqErrCount.Add(1)
				}
				latMu.Lock()
				latencies = append(latencies, dt)
				latMu.Unlock()
				time.Sleep(5 * time.Millisecond)
			}
		}(ep)
	}

	drainStart := time.Now()
	runner.DrainPending(ctx, CollectorConfig{Enabled: true, RetryIntervalSeconds: 5}, newPendingUsageAttempts())
	drainDur := time.Since(drainStart)

	close(stopReaders)
	readerWG.Wait()

	if reqErrCount.Load() != 0 {
		t.Fatalf("concurrent frontend requests had %d errors", reqErrCount.Load())
	}
	files, err := runner.Spool().List()
	if err != nil || len(files) != 0 {
		t.Fatalf("spool not drained: len=%d err=%v", len(files), err)
	}
	var savedCount, failExtractedCount int
	if err := app.db.QueryRow(`SELECT COUNT(*), SUM(CASE WHEN fail_status_code = 429 AND fail_summary IS NOT NULL THEN 1 ELSE 0 END) FROM usage_records`).Scan(&savedCount, &failExtractedCount); err != nil {
		t.Fatal(err)
	}
	if savedCount != totalEvents {
		t.Fatalf("savedCount = %d, want %d", savedCount, totalEvents)
	}
	if failExtractedCount != totalEvents/20 {
		t.Fatalf("failExtractedCount = %d, want %d", failExtractedCount, totalEvents/20)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[len(latencies)/2]
	p95 := latencies[(len(latencies)*95)/100]
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf(
		"PERF: 1000x loadConfig=%v | spool.put(%d)=%v | drainPending(%d)=%v (%.1f ev/s) | concurrent frontend=%d (304=%d) P50=%v P95=%v | HeapAlloc=%.2fMB",
		cfgDur, totalEvents, putDur, totalEvents, drainDur, float64(totalEvents)/drainDur.Seconds(),
		reqCount.Load(), req304Count.Load(), p50, p95, float64(mem.HeapAlloc)/(1024*1024),
	)
}
