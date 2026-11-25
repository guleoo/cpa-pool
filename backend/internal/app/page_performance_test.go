package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestModelCatalogListsBoundConcurrencyPreserveEveryKey(t *testing.T) {
	var active, maximum atomic.Int32
	var mu sync.Mutex
	seen := map[string]int{}
	started := make(chan struct{}, 8)
	gate := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		seen[key]++
		mu.Unlock()
		started <- struct{}{}
		<-gate
		if key == "test-5" {
			http.Error(w, "not allowed", 403)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": key}}})
	}))
	defer server.Close()
	cfg, _ := defaultConfig()
	cfg.Collector.CLIProxyURL = server.URL
	bindings := make([]modelCatalogAPIKey, 8)
	for i := range bindings {
		key := fmt.Sprintf("test-%d", i)
		bindings[i].APIKey = &key
	}
	done := make(chan []modelCatalogListResult, 1)
	go func() { done <- fetchModelCatalogLists(context.Background(), cfg, bindings) }()
	for i := 0; i < modelCatalogConcurrency; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			close(gate)
			t.Fatal("catalog requests were serialized")
		}
	}
	close(gate)
	results := <-done
	if maximum.Load() != modelCatalogConcurrency {
		t.Fatalf("max concurrent requests=%d", maximum.Load())
	}
	for i, result := range results {
		key := fmt.Sprintf("test-%d", i)
		if seen[key] != 1 {
			t.Errorf("key %s requested %d times", key, seen[key])
		}
		if i == 5 {
			if result.Err == nil {
				t.Fatal("per-key upstream error was lost")
			}
			continue
		}
		if result.Err != nil || len(result.Models) != 1 {
			t.Fatalf("result %d: %+v", i, result)
		}
		model := result.Models[0].(map[string]any)
		if model["id"] != key {
			t.Fatalf("result/source order changed: %v != %s", model, key)
		}
	}
}

func TestModelCatalogListsCancelQueuedRequests(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	key := "unused"
	results := fetchModelCatalogLists(ctx, AppConfig{}, []modelCatalogAPIKey{{UserAPIKey: UserAPIKey{APIKey: &key}}, {UserAPIKey: UserAPIKey{APIKey: &key}}})
	for _, result := range results {
		if result.Err != context.Canceled {
			t.Fatalf("canceled result=%+v", result)
		}
	}
}

func TestUserSummaryStreamsHistoryAndPreservesPricingModes(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	today, _ := defaultTodayRange()
	old := today.AddDate(0, 0, -10).Add(time.Hour)
	saveSnapshotMessage(t, a, snapshotMessage("summary-archive", "sk-snapshot-one", "openai", old.Format(time.RFC3339), false))
	if err := a.archiveUsage(ctx, today.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE model_prices SET input_usd_per_million=5,output_usd_per_million=10,fast_enabled=1,fast_input_usd_per_million=7,fast_output_usd_per_million=11,long_context_threshold_tokens=2000000,long_context_input_usd_per_million=13,long_context_output_usd_per_million=17 WHERE provider='openai'`); err != nil {
		t.Fatal(err)
	}
	payloads := []map[string]any{
		{"provider": "openai", "model": "snapshot-model", "input_tokens": 1000000, "output_tokens": 100000, "total_tokens": 1100000, "request_service_tier": "priority"},
		{"provider": "openai", "model": "snapshot-model", "input_tokens": 3000000, "output_tokens": 100000, "total_tokens": 3100000, "request_service_tier": "priority", "failed": true},
		{"provider": "claude", "model": "missing-price", "input_tokens": 200, "cache_read_tokens": 100, "cache_creation_tokens": 50, "output_tokens": 20, "reasoning_tokens": 5, "total_tokens": 999},
	}
	for i, payload := range payloads {
		payload["request_id"] = fmt.Sprintf("summary-today-%d", i)
		payload["api_key"] = "sk-snapshot-one"
		payload["timestamp"] = today.Add(time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		data, _ := json.Marshal(payload)
		saveSnapshotMessage(t, a, data)
	}
	summaries, err := a.userUsageSummaries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := summaries["snapshot-member"]
	if s.Records != 4 || s.SuccessRecords != 3 || s.FailedRecords != 1 || s.TotalTokens != 4200485 {
		t.Fatalf("all-time summary=%+v", s)
	}
	if s.TodayRecords != 3 || s.TodaySuccessRecords != 2 || s.TodayFailedRecords != 1 || s.TodayInputTokens != 4000350 || s.TodayOutputTokens != 200020 || s.TodayReasoningTokens != 5 || s.TodayTotalTokens != 4200375 || s.TodayUnpricedRecords != 1 {
		t.Fatalf("today summary=%+v", s)
	}
	if math.Abs(s.TodayEstimatedCostUSD-48.8) > 1e-8 {
		t.Fatalf("fast/long cost=%v", s.TodayEstimatedCostUSD)
	}
	if s.FirstSeenAt == nil || !s.FirstSeenAt.Equal(old) || s.LastSeenAt == nil || !s.LastSeenAt.Equal(today.Add(3*time.Hour)) || s.LastProvider == nil || *s.LastProvider != "claude" || s.LastModel == nil || *s.LastModel != "missing-price" {
		t.Fatalf("first/last metadata=%+v", s)
	}
	snapshots, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].FrozenCostUSD == nil || math.Abs(*snapshots[0].FrozenCostUSD-.00022) > 1e-8 {
		t.Fatalf("archive cost changed: %+v", snapshots)
	}
}
