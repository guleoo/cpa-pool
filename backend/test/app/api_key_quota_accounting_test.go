package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"
)

func keyAccountingUsage(t *testing.T, id, key, model string, tokens int) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"api_key": key, "request_id": id, "provider": "openai", "model": model,
		"input_tokens": tokens, "timestamp": time.Now().AddDate(0, 0, -40).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func saveKeyAccountingUsage(t *testing.T, a *App, raw []byte, wantCreated bool) UsageRecord {
	t.Helper()
	record, created, err := a.saveUsageMessage(context.Background(), raw)
	if err != nil || created != wantCreated {
		t.Fatalf("save usage: created=%v want=%v err=%v", created, wantCreated, err)
	}
	return record
}

func assertKeyAccountingUsed(t *testing.T, a *App, hash string, want float64, unpriced int) APIKeyQuotaStatus {
	t.Helper()
	status, err := a.apiKeyQuotaStatus(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if status.UsedUSD != want || status.UnpricedRecords != unpriced {
		t.Fatalf("quota used=%v unpriced=%d, want %v/%d", status.UsedUSD, status.UnpricedRecords, want, unpriced)
	}
	return status
}

func keyAccountingLedgerCount(t *testing.T, a *App) int {
	t.Helper()
	var count int
	if err := a.db.QueryRow(`SELECT count(*) FROM api_key_quota_charges`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAPIKeyAccountingTracksFromFirstLimitAcrossRotationAndArchive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	remote := &apiKeyTestCPA{keys: []string{"unrelated-key"}}
	a := newCustomAPIKeyTestApp(t, remote)
	user := &AuthUser{ID: seedQuotaTestUser(t, a, "key-accounting"), Username: "key-accounting"}
	seedQuotaTestPrice(t, a, "openai", "key-accounting-model", 1)
	const oldRawKey = "key-accounting-original"
	key, err := a.createAPIKeyForUser(ctx, user.ID, user.Username, apiKeyPayload{APIKey: oldRawKey, Description: stringPtr("accounting")})
	if err != nil {
		t.Fatal(err)
	}
	beforeLimit := keyAccountingUsage(t, "before-limit", oldRawKey, "key-accounting-model", 1_000_000)
	saveKeyAccountingUsage(t, a, beforeLimit, true)
	if status := assertKeyAccountingUsed(t, a, key.APIKeyHash, 0, 0); status.StartedAt != nil {
		t.Fatal("unlimited key started tracking before the first limit")
	}
	limit := 1.5
	key, err = a.updateAPIKeyQuota(ctx, user.ID, key.APIKeyHash, &limit)
	if err != nil {
		t.Fatal(err)
	}
	if key.Quota.StartedAt == nil {
		t.Fatal("first limit did not start tracking")
	}
	started := *key.Quota.StartedAt
	// Force an unambiguous pre-limit ingestion time, independent of clock precision.
	if _, err := a.db.Exec(`UPDATE usage_records SET created_at=?`, dbTime(started.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := a.recoverQuotaCharges(ctx); err != nil {
		t.Fatal(err)
	}
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 0, 0)
	if got := keyAccountingLedgerCount(t, a); got != 0 {
		t.Fatalf("pre-limit request was charged retroactively: %d", got)
	}
	first := keyAccountingUsage(t, "first-limited", oldRawKey, "key-accounting-model", 750_000)
	saveKeyAccountingUsage(t, a, first, true)
	if status := assertKeyAccountingUsed(t, a, key.APIKeyHash, 0.75, 0); status.Exhausted {
		t.Fatal("key exhausted below its limit")
	}
	keys, _ := remote.snapshot()
	if !slices.Contains(keys, oldRawKey) {
		t.Fatal("key paused below its limit")
	}
	overshoot := keyAccountingUsage(t, "cross-limit", oldRawKey, "key-accounting-model", 1_000_000)
	saveKeyAccountingUsage(t, a, overshoot, true)
	status := assertKeyAccountingUsed(t, a, key.APIKeyHash, 1.75, 0)
	if !status.Exhausted || status.RemainingUSD == nil || *status.RemainingUSD != 0 {
		t.Fatalf("overshoot was not preserved: %+v", status)
	}
	keys, _ = remote.snapshot()
	if slices.Contains(keys, oldRawKey) || !slices.Contains(keys, "unrelated-key") {
		t.Fatalf("incorrect remote keys after exhaustion: %v", keys)
	}
	saveKeyAccountingUsage(t, a, overshoot, false)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 1.75, 0)
	if _, err = a.updateAPIKeyQuota(ctx, user.ID, key.APIKeyHash, nil); err != nil {
		t.Fatal(err)
	}
	status = assertKeyAccountingUsed(t, a, key.APIKeyHash, 1.75, 0)
	if status.LimitUSD != nil || status.Exhausted || status.StartedAt == nil || !status.StartedAt.Equal(started) {
		t.Fatalf("removing limit reset tracking: %+v", status)
	}
	keys, _ = remote.snapshot()
	if !slices.Contains(keys, oldRawKey) {
		t.Fatal("unlimited key was not restored")
	}
	duringUnlimited := keyAccountingUsage(t, "after-remove-limit", oldRawKey, "key-accounting-model", 250_000)
	saveKeyAccountingUsage(t, a, duringUnlimited, true)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 2, 0)
	limit = 3
	if _, err = a.updateAPIKeyQuota(ctx, user.ID, key.APIKeyHash, &limit); err != nil {
		t.Fatal(err)
	}
	status = assertKeyAccountingUsed(t, a, key.APIKeyHash, 2, 0)
	if status.RemainingUSD == nil || *status.RemainingUSD != 1 {
		t.Fatalf("raised limit lost accumulated use: %+v", status)
	}
	const newRawKey = "key-accounting-replacement"
	rotated, err := a.updateCurrentUserAPIKey(ctx, user, key.APIKeyHash, apiKeyPayload{APIKey: newRawKey})
	if err != nil {
		t.Fatal(err)
	}
	status = assertKeyAccountingUsed(t, a, rotated.APIKeyHash, 2, 0)
	if status.StartedAt == nil || !status.StartedAt.Equal(started) {
		t.Fatal("rotation reset tracking start")
	}
	lateOldHash := keyAccountingUsage(t, "late-original-key", oldRawKey, "key-accounting-model", 500_000)
	late := saveKeyAccountingUsage(t, a, lateOldHash, true)
	if late.UsageUsername == nil || *late.UsageUsername != user.Username {
		t.Fatal("late old-hash request lost its owner")
	}
	saveKeyAccountingUsage(t, a, lateOldHash, false)
	assertKeyAccountingUsed(t, a, rotated.APIKeyHash, 2.5, 0)
	if got := keyAccountingLedgerCount(t, a); got != 4 {
		t.Fatalf("ledger count=%d, want 4", got)
	}
	owner, err := a.getUser(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if owner.QuotaLifetimeUSD != nil || owner.QuotaMonthlyUSD != nil || owner.QuotaMonthUsedUSD != 0 {
		t.Fatal("key limit mutated legacy user quota columns")
	}
	if err := a.archiveUsage(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if count := snapshotCount(t, a, "usage_records"); count != 0 {
		t.Fatalf("old details not archived: %d", count)
	}
	if got := keyAccountingLedgerCount(t, a); got != 4 {
		t.Fatalf("archive removed key ledger: %d", got)
	}
	assertKeyAccountingUsed(t, a, rotated.APIKeyHash, 2.5, 0)
	for _, raw := range [][]byte{beforeLimit, first, overshoot, duringUnlimited, lateOldHash} {
		saveKeyAccountingUsage(t, a, raw, false)
	}
	if got := keyAccountingLedgerCount(t, a); got != 4 {
		t.Fatalf("archived replay added charges: %d", got)
	}
	assertKeyAccountingUsed(t, a, rotated.APIKeyHash, 2.5, 0)
	final := keyAccountingUsage(t, "exact-limit-new-key", newRawKey, "key-accounting-model", 500_000)
	saveKeyAccountingUsage(t, a, final, true)
	if status := assertKeyAccountingUsed(t, a, rotated.APIKeyHash, 3, 0); !status.Exhausted {
		t.Fatal("exact limit did not exhaust the key")
	}
	keys, _ = remote.snapshot()
	if slices.Contains(keys, oldRawKey) || slices.Contains(keys, newRawKey) {
		t.Fatalf("exhaustion left a rotated key active: %v", keys)
	}
}

func TestAPIKeyAccountingUnpricedUsageCountedOnlyOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{})
	uid := seedQuotaTestUser(t, a, "unpriced-key-user")
	limit := 5.0
	key, err := a.createAPIKeyForUser(ctx, uid, "unpriced-key-user", apiKeyPayload{APIKey: "unpriced-accounting-key", Description: stringPtr("unknown"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	raw := keyAccountingUsage(t, "unpriced-once", *key.APIKey, "missing-key-price", 1_000_000)
	saveKeyAccountingUsage(t, a, raw, true)
	saveKeyAccountingUsage(t, a, raw, false)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 0, 1)
	seedQuotaTestPrice(t, a, "openai", "missing-key-price", 1)
	if err := a.recoverQuotaCharges(ctx); err != nil {
		t.Fatal(err)
	}
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 0, 1)
	saveKeyAccountingUsage(t, a, keyAccountingUsage(t, "new-priced-usage", *key.APIKey, "missing-key-price", 1_000_000), true)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 1, 1)
	if got := keyAccountingLedgerCount(t, a); got != 2 {
		t.Fatalf("unpriced ledger was duplicated or repriced: %d", got)
	}
}

func TestAPIKeyAccountingSyncFailureCanRecoverWithoutRecharging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	remote := &apiKeyTestCPA{keys: []string{"untouched-key"}}
	a := newCustomAPIKeyTestApp(t, remote)
	uid := seedQuotaTestUser(t, a, "sync-key-user")
	seedQuotaTestPrice(t, a, "openai", "key-accounting-model", 1)
	limit := 1.0
	key, err := a.createAPIKeyForUser(ctx, uid, "sync-key-user", apiKeyPayload{APIKey: "sync-accounting-key", Description: stringPtr("sync"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.putStatus = http.StatusServiceUnavailable
	remote.mu.Unlock()
	raw := keyAccountingUsage(t, "sync-failing-charge", *key.APIKey, "key-accounting-model", 1_250_000)
	saveKeyAccountingUsage(t, a, raw, true)
	status := assertKeyAccountingUsed(t, a, key.APIKeyHash, 1.25, 0)
	if !status.Exhausted || status.SyncError == nil {
		t.Fatalf("sync error was hidden or charge lost: %+v", status)
	}
	keys, _ := remote.snapshot()
	if !slices.Contains(keys, *key.APIKey) {
		t.Fatal("failing CPA write unexpectedly changed remote keys")
	}
	remote.mu.Lock()
	remote.putStatus = 0
	remote.mu.Unlock()
	// Reopen the same SQLite database and let the startup runner retry even
	// though collection itself is disabled. Committed fees must survive.
	dataDir := a.runtime().DataDir
	a.Close()
	a, err = NewWithOptions(ctx, NewOptions{DataDir: dataDir, RequireReady: true, StartBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	deadline := time.Now().Add(3 * time.Second)
	for {
		status, err = a.apiKeyQuotaStatus(ctx, key.APIKeyHash)
		if err != nil {
			t.Fatal(err)
		}
		keys, _ = remote.snapshot()
		if status.SyncError == nil && !slices.Contains(keys, *key.APIKey) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("startup did not retry failed revocation: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	saveKeyAccountingUsage(t, a, raw, false)
	status = assertKeyAccountingUsed(t, a, key.APIKeyHash, 1.25, 0)
	if status.SyncError != nil || keyAccountingLedgerCount(t, a) != 1 {
		t.Fatalf("sync recovery changed accounting or retained error: %+v", status)
	}
	keys, _ = remote.snapshot()
	if slices.Contains(keys, *key.APIKey) || !slices.Contains(keys, "untouched-key") {
		t.Fatalf("recovered sync has wrong keys: %v", keys)
	}
}

func TestAPIKeyAccountingPendingChargeSurvivesArchiveAndRecoversOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{})
	uid := seedQuotaTestUser(t, a, "pending-key-user")
	seedQuotaTestPrice(t, a, "openai", "key-accounting-model", 1)
	limit := 10.0
	key, err := a.createAPIKeyForUser(ctx, uid, "pending-key-user", apiKeyPayload{APIKey: "pending-accounting-key", Description: stringPtr("pending"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec(`CREATE TRIGGER fail_key_charge BEFORE INSERT ON api_key_quota_charges BEGIN SELECT RAISE(ABORT,'injected key charge failure'); END`); err != nil {
		t.Fatal(err)
	}
	raw := keyAccountingUsage(t, "recover-pending", *key.APIKey, "key-accounting-model", 2_000_000)
	if _, _, err := a.saveUsageMessage(ctx, raw); err == nil {
		t.Fatal("expected injected billing error")
	}
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 0, 0)
	if err := a.archiveUsage(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 1 || snapshotCount(t, a, "usage_snapshots") != 0 {
		t.Fatal("archive discarded usage with pending key accounting")
	}
	if _, err := a.db.Exec(`DROP TRIGGER fail_key_charge`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		a.runtime().UsageMu.Lock()
		err = a.recoverQuotaCharges(ctx)
		a.runtime().UsageMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 2, 0)
	if err := a.archiveUsage(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if snapshotCount(t, a, "usage_records") != 0 || snapshotCount(t, a, "usage_snapshots") != 1 || keyAccountingLedgerCount(t, a) != 1 {
		t.Fatal("recovery or archive lost/doubled the key charge")
	}
	saveKeyAccountingUsage(t, a, raw, false)
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 2, 0)
}

func TestAPIKeyAccountingConcurrentUsageAndReplay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newCustomAPIKeyTestApp(t, &apiKeyTestCPA{})
	uid := seedQuotaTestUser(t, a, "concurrent-key-user")
	seedQuotaTestPrice(t, a, "openai", "concurrent-key-model", 1)
	limit := 100.0
	key, err := a.createAPIKeyForUser(ctx, uid, "concurrent-key-user", apiKeyPayload{APIKey: "concurrent-budget-key", Description: stringPtr("concurrent"), LimitUSD: &limit})
	if err != nil {
		t.Fatal(err)
	}
	duplicate := keyAccountingUsage(t, "duplicate", *key.APIKey, "concurrent-key-model", 10_000)
	const workers = 24
	unique := make([][]byte, workers)
	for i := range unique {
		unique[i] = keyAccountingUsage(t, fmt.Sprint("unique-", i), *key.APIKey, "concurrent-key-model", 10_000)
	}
	var wg sync.WaitGroup
	failures := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(raw []byte) {
			defer wg.Done()
			for _, event := range [][]byte{duplicate, raw} {
				if _, _, e := a.saveUsageMessage(ctx, event); e != nil {
					failures <- e
				}
			}
		}(unique[i])
	}
	wg.Wait()
	close(failures)
	for e := range failures {
		t.Error(e)
	}
	assertKeyAccountingUsed(t, a, key.APIKeyHash, 0.25, 0)
	if got := keyAccountingLedgerCount(t, a); got != 25 {
		t.Fatalf("concurrent ledger count=%d want25", got)
	}
}
