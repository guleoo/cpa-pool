package usage

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type CollectorRunner struct {
	svc *Service
	mu               sync.Mutex
	stateMu          sync.Mutex
	issueMu          sync.Mutex
	issues           map[string]string
	stop             chan struct{}
	done             chan struct{}
	cancel           context.CancelFunc
	notify           chan struct{}
	spool            *usagePendingSpool
	enabled          atomic.Bool
	lastRemoteSyncAt time.Time
	remoteIdentity   string
	pollInterval     time.Duration
	retryInterval    time.Duration
}

func (r *CollectorRunner) configPollInterval() time.Duration {
	if r.pollInterval > 0 {
		return r.pollInterval
	}
	return time.Second
}

func (r *CollectorRunner) subscriptionRetryDelay(seconds float64) time.Duration {
	if r.retryInterval > 0 {
		return r.retryInterval
	}
	return durationSeconds(seconds)
}

type collectorPatch struct {
	Running          *bool
	LastPollAt       *time.Time
	LastSuccessAt    *time.Time
	LastError        *string
	RemoteEnabledSet bool
	RemoteEnabled    *bool
	RecordsDelta     int
}

func NewCollectorRunner(svc *Service) *CollectorRunner {
	return &CollectorRunner{svc: svc, spool: newUsagePendingSpool(svc.rt.DataDir)}
}

func (r *CollectorRunner) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		select {
		case <-r.done:
		default:
			return
		}
	}
	r.stop = make(chan struct{})
	r.done = make(chan struct{})
	r.notify = make(chan struct{}, 1)
	r.issues = map[string]string{}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go r.loop(ctx)
}

func (r *CollectorRunner) Stop() {
	r.mu.Lock()
	if r.stop == nil || r.done == nil {
		r.mu.Unlock()
		return
	}
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	r.cancel()
	done := r.done
	r.mu.Unlock()
	<-done
}

func (r *CollectorRunner) loop(ctx context.Context) {
	var workers sync.WaitGroup
	defer func() {
		workers.Wait()
		stateCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = r.updateState(stateCtx, collectorPatch{Running: boolPtr(false)})
		close(r.done)
	}()
	// Establish the protected on-disk inbox before receiving any broadcast.
	for {
		if ctx.Err() != nil {
			return
		}
		if err := r.spool.prepare(); err != nil {
			r.setIssue(ctx, "storage", err)
			if r.sleepOrStop(r.configPollInterval()) {
				return
			}
			continue
		}
		break
	}
	workers.Add(2)
	go func() { defer workers.Done(); r.ingestPending(ctx) }()
	go func() { defer workers.Done(); r.remoteUsageLoop(ctx) }()
	for {
		if ctx.Err() != nil {
			return
		}
		cfg, err := r.svc.rt.LoadConfig(ctx)
		if err != nil {
			r.setIssue(ctx, "connection", err)
			if r.sleepOrStop(r.configPollInterval()) {
				return
			}
			continue
		}
		r.enabled.Store(cfg.Collector.Enabled)
		if !cfg.Collector.Enabled {
			_ = r.updateState(ctx, collectorPatch{Running: boolPtr(false)})
			if r.sleepOrStop(r.configPollInterval()) {
				return
			}
			continue
		}
		err = r.subscribeUsage(ctx, cfg.Collector)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errCollectorConfigChanged) {
			continue
		}
		r.setIssue(ctx, "connection", err)
		if r.waitSubscriptionRetry(ctx, cfg.Collector, r.subscriptionRetryDelay(cfg.Collector.RetryIntervalSeconds)) {
			return
		}
	}
}

// Preserve independent failures: a successful reconnect cannot hide an inbox
// write failure or an unsuccessful database insert.
func (r *CollectorRunner) setIssue(ctx context.Context, kind string, err error) {
	r.issueMu.Lock()
	defer r.issueMu.Unlock()
	if r.issues == nil {
		r.issues = map[string]string{}
	}
	if err == nil {
		if _, exists := r.issues[kind]; !exists && kind != "connection" && kind != "ingestion" {
			return
		}
		delete(r.issues, kind)
	} else {
		message := err.Error()
		if len(message) > 1000 {
			message = message[:1000]
		}
		r.issues[kind] = message
	}
	parts := []string{}
	for _, key := range []string{"connection", "storage", "inbox", "ingestion", "remote"} {
		if message := r.issues[key]; message != "" {
			parts = append(parts, key+": "+message)
		}
	}
	message := strings.Join(parts, "; ")
	_ = r.updateState(ctx, collectorPatch{LastError: &message})
}

func (r *CollectorRunner) signalPending() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

func (r *CollectorRunner) remoteUsageLoop(ctx context.Context) {
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for {
		cfg, err := r.svc.rt.LoadConfig(ctx)
		if err == nil && cfg.Collector.Enabled && strings.TrimSpace(cfg.Collector.ManagementKey) != "" {
			r.syncRemoteUsageEnabled(ctx, cfg)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (r *CollectorRunner) sleepOrStop(delay time.Duration) bool {
	if delay <= 0 {
		delay = time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-r.stop:
		return true
	case <-timer.C:
		return false
	}
}

func (r *CollectorRunner) syncRemoteUsageEnabled(ctx context.Context, cfg core.AppConfig) {
	identity := cfg.Collector.CLIProxyURL + "\x00" + cfg.Collector.ManagementKey
	r.mu.Lock()
	if r.remoteIdentity == identity && !r.lastRemoteSyncAt.IsZero() && time.Since(r.lastRemoteSyncAt) < time.Minute {
		r.mu.Unlock()
		return
	}
	r.lastRemoteSyncAt = time.Now()
	r.remoteIdentity = identity
	r.mu.Unlock()

	remoteEnabled, message := r.remoteUsageEnabled(ctx, cfg)
	patch := collectorPatch{RemoteEnabledSet: true, RemoteEnabled: remoteEnabled}
	if message != nil {
		r.setIssue(ctx, "remote", errors.New(*message))
	} else {
		r.setIssue(ctx, "remote", nil)
		if !cfg.Collector.Enabled {
			emptyError := ""
			patch.LastError = &emptyError
		}
	}
	_ = r.updateState(ctx, patch)
}

func (r *CollectorRunner) remoteUsageEnabled(ctx context.Context, cfg core.AppConfig) (*bool, *string) {
	headers := core.ManagementHeaders(cfg.Collector.ManagementKey)
	target := core.MakeURL(cfg.Collector.CLIProxyURL, "/v0/management/usage-statistics-enabled", nil)
	response, payload, err := core.DoJSON(ctx, core.HTTPClient(8*time.Second), http.MethodGet, target, headers, nil)
	if err != nil {
		message := "远程 usage 开关查询失败：" + err.Error()
		return nil, &message
	}
	r.svc.rt.RecordCPAVersion(cfg.Collector.CLIProxyURL, response)
	current := parseRemoteUsageEnabled(response, payload)
	if current != nil && *current {
		return current, nil
	}
	response, _, err = core.DoJSON(ctx, core.HTTPClient(8*time.Second), http.MethodPut, target, headers, map[string]bool{"value": true})
	if err != nil {
		message := "远程 usage 开关开启失败：" + err.Error()
		return current, &message
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := fmt.Sprintf("远程 usage 开关开启失败：HTTP %d", response.StatusCode)
		return current, &message
	}
	enabled := true
	return &enabled, nil
}

func parseRemoteUsageEnabled(response *http.Response, payload []byte) *bool {
	if response == nil || response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil
	}
	var raw map[string]any
	if json.Unmarshal(payload, &raw) != nil {
		return nil
	}
	if value, ok := raw["usage-statistics-enabled"].(bool); ok {
		return &value
	}
	return nil
}

func (r *CollectorRunner) updateState(ctx context.Context, patch collectorPatch) error {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	state, err := r.svc.deps.Auth.CollectorState(ctx)
	if err != nil {
		return err
	}
	if patch.Running != nil {
		state.Running = *patch.Running
	}
	if patch.LastPollAt != nil {
		state.LastPollAt = patch.LastPollAt
	}
	if patch.LastSuccessAt != nil {
		state.LastSuccessAt = patch.LastSuccessAt
	}
	if patch.LastError != nil {
		state.LastError = patch.LastError
	}
	if patch.RemoteEnabledSet {
		state.RemoteEnabled = patch.RemoteEnabled
	}
	state.RecordsCollected += patch.RecordsDelta

	var lastPoll, lastSuccess, lastError, remoteEnabled any
	if state.LastPollAt != nil {
		lastPoll = core.DBTime(*state.LastPollAt)
	}
	if state.LastSuccessAt != nil {
		lastSuccess = core.DBTime(*state.LastSuccessAt)
	}
	if state.LastError != nil && strings.TrimSpace(*state.LastError) != "" {
		lastError = *state.LastError
	}
	if state.RemoteEnabled != nil {
		remoteEnabled = *state.RemoteEnabled
	}
	_, err = r.svc.rt.DB.ExecContext(ctx, `
		UPDATE collector_state
		SET running = ?, last_poll_at = ?, last_success_at = ?, last_error = ?,
		    remote_enabled = ?, records_collected = ?, updated_at = ?
		WHERE id = 1
	`, state.Running, lastPoll, lastSuccess, lastError, remoteEnabled, state.RecordsCollected, core.DBTime(time.Now()))
	return err
}

func boolPtr(value bool) *bool {
	return &value
}

func durationSeconds(value float64) time.Duration {
	if value <= 0 {
		value = 1
	}
	return time.Duration(value * float64(time.Second))
}
