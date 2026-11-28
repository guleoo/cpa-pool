package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The inbox contains sensitive raw telemetry. It is private to the Helper
// process and is never exposed by an API or embedded in a release artifact.
type usagePendingSpool struct{ dir string }

func newUsagePendingSpool(dataDir string) *usagePendingSpool {
	return &usagePendingSpool{dir: filepath.Join(dataDir, "usage-pending")}
}
func syncPendingDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func pendingPayloadName(payload []byte) string {
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]) + ".json"
}
func (s *usagePendingSpool) prepare() error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(s.dir, 0700); err != nil {
		return err
	}
	if err := syncPendingDirectory(filepath.Dir(s.dir)); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	// A crash after a temporary file was synced but before rename still leaves
	// its payload recoverable. Incomplete content remains pending for review.
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), ".receiving-") {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		payload, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.Rename(path, filepath.Join(s.dir, pendingPayloadName(payload))); err != nil {
			return err
		}
	}
	return syncPendingDirectory(s.dir)
}
func (s *usagePendingSpool) put(payload []byte) error {
	target := filepath.Join(s.dir, pendingPayloadName(payload))
	if _, err := os.Stat(target); err == nil {
		// A prior rename may have succeeded before directory fsync failed.
		return syncPendingDirectory(s.dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".receiving-")
	if err != nil {
		return err
	}
	temporary := f.Name()
	renamed := false
	defer f.Close()
	defer func() {
		if !renamed {
			_ = os.Remove(temporary)
		}
	}()
	// Failed writes are retried from the full in-memory message. On a crash,
	// any surviving temporary payload is recovered by prepare().
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(payload); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, target); err != nil {
		return err
	}
	renamed = true
	return syncPendingDirectory(s.dir)
}
func (s *usagePendingSpool) list() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			result = append(result, filepath.Join(s.dir, entry.Name()))
		}
	}
	return result, nil
}
func (s *usagePendingSpool) read(path string) ([]byte, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if filepath.Base(path) != pendingPayloadName(payload) {
		return nil, errors.New("待处理用量文件校验失败，已保留原文件")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil || len(object) == 0 {
		return nil, errors.New("待处理用量不是有效的记录对象，已保留原文件")
	}
	return payload, nil
}
func (s *usagePendingSpool) acknowledge(path string, payload []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncPendingDirectory(s.dir); err != nil {
		// Retain a replayable payload if cleanup could not be made durable.
		// Replaying is safe even if the original directory entry reappears.
		return errors.Join(err, s.put(payload))
	}
	return nil
}

type pendingSpoolAck struct {
	path    string
	payload []byte
}

// acknowledgeBatch removes all committed inbox files and performs a single
// directory fsync for the entire batch instead of 2 fsyncs per record.
func (s *usagePendingSpool) acknowledgeBatch(items []pendingSpoolAck) map[string]error {
	errs := map[string]error{}
	if len(items) == 0 {
		return errs
	}
	removed := make([]pendingSpoolAck, 0, len(items))
	for _, item := range items {
		if err := os.Remove(item.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs[item.path] = err
			continue
		}
		removed = append(removed, item)
	}
	if len(removed) > 0 {
		if err := syncPendingDirectory(s.dir); err != nil {
			for _, item := range removed {
				errs[item.path] = errors.Join(err, s.put(item.payload))
			}
		}
	}
	return errs
}

type pendingUsageAttempts struct {
	retryAfter map[string]time.Time
	failures   map[string]error
}

func newPendingUsageAttempts() *pendingUsageAttempts {
	return &pendingUsageAttempts{retryAfter: map[string]time.Time{}, failures: map[string]error{}}
}

func (a *pendingUsageAttempts) nextWait() time.Duration {
	if len(a.failures) == 0 {
		return 15 * time.Second
	}
	now := time.Now()
	minWait := 15 * time.Second
	for path := range a.failures {
		retryAt := a.retryAfter[path]
		wait := time.Until(retryAt)
		if wait <= 0 {
			return 200 * time.Millisecond
		}
		if wait < minWait {
			minWait = wait
		}
		_ = now
	}
	if minWait < 200*time.Millisecond {
		return 200 * time.Millisecond
	}
	return minWait
}

func (r *CollectorRunner) ingestPending(ctx context.Context) {
	attempts := newPendingUsageAttempts()
	for {
		if ctx.Err() != nil {
			return
		}
		if r.enabled.Load() {
			cfg, err := r.app.loadConfig(ctx)
			if err == nil && cfg.Collector.Enabled {
				r.drainPending(ctx, cfg.Collector, attempts)
			}
		}
		wait := attempts.nextWait()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.notify:
			timer.Stop()
		case <-timer.C:
		}
	}
}
func (r *CollectorRunner) drainPending(ctx context.Context, cfg CollectorConfig, attempts *pendingUsageAttempts) {
	if !cfg.Enabled || !r.enabled.Load() || ctx.Err() != nil {
		return
	}
	files, err := r.spool.list()
	if err != nil {
		r.setIssue(ctx, "inbox", err)
		return
	}
	r.setIssue(ctx, "inbox", nil)
	if len(files) == 0 {
		if len(attempts.failures) > 0 {
			clear(attempts.failures)
			clear(attempts.retryAfter)
			r.setIssue(ctx, "ingestion", nil)
		}
		return
	}
	seen := map[string]bool{}
	var toAck []pendingSpoolAck
	inserted := 0
	var batchPrices map[[2]string]ModelPrice
	for _, path := range files {
		seen[path] = true
		if !r.enabled.Load() || ctx.Err() != nil {
			break
		}
		if time.Now().Before(attempts.retryAfter[path]) {
			continue
		}
		payload, err := r.spool.read(path)
		if err == nil {
			recordCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_, created, saveErr := r.app.saveUsageMessageWithPrices(recordCtx, payload, &batchPrices)
			cancel()
			err = saveErr
			if err == nil {
				if created {
					inserted++
				}
				toAck = append(toAck, pendingSpoolAck{path: path, payload: payload})
			}
		}
		if err != nil {
			attempts.failures[path] = fmt.Errorf("%s: %w", filepath.Base(path), err)
			attempts.retryAfter[path] = time.Now().Add(durationSeconds(cfg.RetryIntervalSeconds))
			// Keep processing later records even if one event cannot be saved.
			continue
		}
		delete(attempts.failures, path)
		delete(attempts.retryAfter, path)
	}
	for path := range attempts.failures {
		if !seen[path] {
			delete(attempts.failures, path)
			delete(attempts.retryAfter, path)
		}
	}
	failures := []error{}
	// File order is stable, making multi-error status deterministic.
	for _, path := range files {
		if err := attempts.failures[path]; err != nil {
			failures = append(failures, err)
			if len(failures) == 3 {
				break
			}
		}
	}
	if len(toAck) > 0 {
		now := time.Now()
		_ = r.updateState(ctx, collectorPatch{LastSuccessAt: &now, RecordsDelta: inserted})
		ackErrs := r.spool.acknowledgeBatch(toAck)
		for _, item := range toAck {
			if ackErr, failed := ackErrs[item.path]; failed {
				attempts.failures[item.path] = fmt.Errorf("%s: %w", filepath.Base(item.path), ackErr)
				attempts.retryAfter[item.path] = time.Now().Add(durationSeconds(cfg.RetryIntervalSeconds))
				if len(failures) < 3 {
					failures = append(failures, attempts.failures[item.path])
				}
			}
		}
	}
	r.setIssue(ctx, "ingestion", errors.Join(failures...))
}

type tryLocker interface {
	TryLock() bool
}

// saveUsageMessage uses this so an interrupted collector never waits forever
// behind a different operation's usage mutex while shutting down.
// Uses bounded progressive backoff (5ms -> 15ms -> 40ms) instead of flat 5ms spinning.
func lockUsageForCollector(ctx context.Context, mu tryLocker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if mu.TryLock() {
		return nil
	}
	delay := 5 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if mu.TryLock() {
			return nil
		}
		if delay < 40*time.Millisecond {
			delay *= 2
			if delay > 40*time.Millisecond {
				delay = 40 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}

func rLockUsageForCollector(ctx context.Context, mu *sync.RWMutex) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if mu.TryRLock() {
		return nil
	}
	delay := 5 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if mu.TryRLock() {
			return nil
		}
		if delay < 40*time.Millisecond {
			delay *= 2
			if delay > 40*time.Millisecond {
				delay = 40 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}
