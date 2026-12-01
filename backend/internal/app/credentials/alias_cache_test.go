package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func expireAliasCache(a *Service) {
	c := &a.aliases
	c.mu.Lock()
	c.nextRefresh = time.Time{}
	c.mu.Unlock()
}
func waitAliasCache(t *testing.T, a *Service) {
	t.Helper()
	c := &a.aliases
	c.mu.Lock()
	done := c.pending
	c.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("alias refresh did not finish")
		}
	}
}
func aliasTestRecords() []core.UsageRecord {
	index, provider := "one", "codex"
	return []core.UsageRecord{{ID: 1, AuthIndex: &index, Provider: &provider}}
}

func TestCredentialAliasesStayStableThroughSlowAndFailedRefreshes(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var mode atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch mode.Load() {
		case 1:
			started <- struct{}{}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		case 2:
			http.Error(w, "unavailable", 503)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"files": []any{map[string]any{"name": "one.json", "auth_index": "one", "provider": "codex", "email": "one@example.com", "note": "Work account", "access_token": "NEVER_CACHE"}}})
	})
	records := aliasTestRecords()
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Work account" {
		t.Fatalf("cold alias %q", got)
	}
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Work account" || calls.Load() != 1 {
		t.Fatal("warm alias refetched or disappeared")
	}
	mode.Store(1)
	expireAliasCache(a)
	for range 3 {
		if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Work account" {
			t.Fatalf("slow refresh dropped alias: %q", got)
		}
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh not started")
	}
	if calls.Load() != 2 {
		t.Fatalf("duplicate inflight requests %d", calls.Load())
	}
	close(gate)
	waitAliasCache(t, a)
	mode.Store(2)
	expireAliasCache(a)
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Work account" {
		t.Fatal("failure dropped alias")
	}
	waitAliasCache(t, a)
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Work account" {
		t.Fatal("failure replaced previous successful aliases")
	}
	c := &a.aliases
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range c.items {
		if item.Raw != nil || item.usageMatcher != nil {
			t.Fatal("alias cache retained raw credentials")
		}
	}
}

func TestCredentialAliasEditClearAndDeleteBeatOlderInflightInventory(t *testing.T) {
	t.Parallel()
	var note atomic.Value
	note.Store("First")
	var block atomic.Bool
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	var removed atomic.Bool
	a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			var fields map[string]any
			json.NewDecoder(r.Body).Decode(&fields)
			note.Store(fields["note"].(string))
			core.WriteJSON(w, 200, map[string]any{"status": "ok"})
			return
		}
		if r.Method == http.MethodDelete {
			removed.Store(true)
			core.WriteJSON(w, 200, map[string]any{"status": "ok"})
			return
		}
		captured := note.Load()
		if block.Load() {
			started <- struct{}{}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		files := []any{}
		if !removed.Load() {
			files = append(files, map[string]any{"name": "one.json", "auth_index": "one", "provider": "codex", "note": captured})
		}
		core.WriteJSON(w, 200, map[string]any{"files": files})
	})
	records := aliasTestRecords()
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "First" {
		t.Fatal(got)
	}
	a.aliases.mu.Lock()
	item := a.aliases.items[0]
	a.aliases.mu.Unlock()
	block.Store(true)
	expireAliasCache(a)
	_ = a.usageCredentialAliases(context.Background(), records, true)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stale fetch not started")
	}
	if _, err := a.credentialAction(context.Background(), item, "note", map[string]any{"note": "Changed"}); err != nil {
		t.Fatal(err)
	}
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Changed" {
		t.Fatal(got)
	}
	block.Store(false)
	close(gate)
	waitAliasCache(t, a)
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Changed" {
		t.Fatalf("old response resurrected %q", got)
	}
	waitAliasCache(t, a)
	if _, err := a.credentialAction(context.Background(), item, "note", map[string]any{"note": ""}); err != nil {
		t.Fatal(err)
	}
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "" {
		t.Fatalf("cleared alias %q", got)
	}
	waitAliasCache(t, a)
	if _, err := a.credentialAction(context.Background(), item, "note", map[string]any{"note": "Replacement"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.credentialAction(context.Background(), item, "delete", nil); err != nil {
		t.Fatal(err)
	}
	if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "" {
		t.Fatalf("deleted alias remains %q", got)
	}
}

func TestCredentialAliasColdRequestsShareFetchAndRespectCallerCancellation(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	gate := make(chan struct{})
	a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		core.WriteJSON(w, 200, map[string]any{"files": []any{map[string]any{"name": "one.json", "auth_index": "one", "provider": "codex", "note": "Shared"}}})
	})
	records := aliasTestRecords()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := a.usageCredentialAliases(ctx, records, true); len(got) != 0 {
		t.Fatal(got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := a.usageCredentialAliases(context.Background(), records, true)[1]; got != "Shared" {
				t.Errorf("shared alias %q", got)
			}
		}()
	}
	// Waiting for one upstream request makes the concurrency assertion deterministic.
	deadline := time.After(time.Second)
	for calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("fetch not started")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	close(gate)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("cold requests=%d", calls.Load())
	}
	before := calls.Load()
	if got := a.usageCredentialAliases(context.Background(), records, false); len(got) != 0 {
		t.Fatal(got)
	}
	if got := a.usageCredentialAliases(context.Background(), nil, true); len(got) != 0 {
		t.Fatal(got)
	}
	if calls.Load() != before {
		t.Fatal("member or empty page contacted CPA")
	}
}

func TestCredentialAliasConfigSwitchDoesNotReuseOtherCPAAliases(t *testing.T) {
	t.Parallel()
	first := httptestAliasServer(t, "First")
	second := httptestAliasServer(t, "Second")
	a, _ := newTestCredentialsService(t, first)
	if got := a.usageCredentialAliases(context.Background(), aliasTestRecords(), true)[1]; got != "First" {
		t.Fatal(got)
	}
	remote := httptest.NewServer(second)
	defer remote.Close()
	cfg, err := a.rt.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Collector.CLIProxyURL = remote.URL
	if err := a.rt.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if got := a.usageCredentialAliases(context.Background(), aliasTestRecords(), true)[1]; got != "Second" {
		t.Fatalf("cross-CPA cache alias %q", got)
	}
}
func httptestAliasServer(t *testing.T, note string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, 200, map[string]any{"files": []any{map[string]any{"name": "one.json", "auth_index": "one", "provider": "codex", "note": note}}})
	}
}
