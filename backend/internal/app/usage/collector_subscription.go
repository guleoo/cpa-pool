package usage

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"
)

var errCollectorConfigChanged = errors.New("collector configuration changed")

func sameSubscription(a, b core.CollectorConfig) bool {
	return a.Enabled == b.Enabled && a.CLIProxyURL == b.CLIProxyURL && a.ManagementKey == b.ManagementKey && a.QueueName == b.QueueName
}

func (r *CollectorRunner) subscribeUsage(parent context.Context, cfg core.CollectorConfig) (result error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	changed := make(chan struct{})
	defer func() {
		if parent.Err() != nil {
			result = parent.Err()
			return
		}
		select {
		case <-changed:
			result = errCollectorConfigChanged
		default:
		}
	}()
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		ticker := time.NewTicker(r.configPollInterval())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			next, err := r.svc.rt.LoadConfig(ctx)
			if err == nil {
				r.enabled.Store(next.Collector.Enabled)
				if !sameSubscription(cfg, next.Collector) {
					r.mu.Lock()
					r.lastRemoteSyncAt = time.Time{}
					r.mu.Unlock()
					close(changed)
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-watched }()
	client, err := dialCollectorSubscription(ctx, cfg.CLIProxyURL)
	if err != nil {
		return err
	}
	stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer func() { stopClose(); _ = client.Close() }()
	if err := client.Auth(cfg.ManagementKey); err != nil {
		return errors.New("CPA 实时订阅鉴权失败")
	}
	channel := cfg.QueueName
	if channel == "" {
		channel = "usage"
	}
	if err := client.Subscribe(channel); err != nil {
		return err
	}
	r.setIssue(ctx, "connection", nil)
	now := time.Now()
	_ = r.updateState(ctx, collectorPatch{Running: boolPtr(true), LastPollAt: &now})
	r.signalPending()
	storageFailed := false
	for {
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			return errCollectorConfigChanged
		}
		if err := client.SetReadDeadline(time.Now().Add(35 * time.Second)); err != nil {
			return err
		}
		receivedChannel, payload, err := client.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				if parent.Err() != nil {
					return parent.Err()
				}
				return errCollectorConfigChanged
			}
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				if err := client.SendSubscribePing(); err != nil {
					return err
				}
				continue
			}
			return err
		}
		if receivedChannel != channel || payload == "" || collectorControlPayload(payload) {
			continue
		}
		// Never hand an event to the database before its inbox file is durable.
		// On a storage error retain this message in memory and stop reading more.
		for {
			if err := r.spool.put([]byte(payload)); err != nil {
				storageFailed = true
				r.setIssue(ctx, "storage", err)
				if r.sleepOrStop(r.configPollInterval()) {
					return parent.Err()
				}
				if ctx.Err() != nil {
					return errCollectorConfigChanged
				}
				continue
			}
			break
		}
		if storageFailed {
			r.setIssue(ctx, "storage", nil)
			storageFailed = false
		}
		r.signalPending()
	}
}

// CPA broadcasts capability/refresh control frames alongside request events.
func collectorControlPayload(payload string) bool {
	var control map[string]bool
	if json.Unmarshal([]byte(payload), &control) != nil || len(control) != 1 {
		return false
	}
	return control["refresh"] || control["support_refresh"]
}

// Retrying an unavailable endpoint must not delay a settings change until an
// arbitrarily long retry interval has elapsed.
func (r *CollectorRunner) waitSubscriptionRetry(ctx context.Context, cfg core.CollectorConfig, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	changes := time.NewTicker(r.configPollInterval())
	defer changes.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-timer.C:
			return false
		case <-changes.C:
			next, err := r.svc.rt.LoadConfig(ctx)
			if err == nil && !sameSubscription(cfg, next.Collector) {
				r.enabled.Store(next.Collector.Enabled)
				return false
			}
		}
	}
}
