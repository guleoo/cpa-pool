package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

const credentialAliasRefreshInterval = 5 * time.Second

type credentialAliasCache struct {
	mu          sync.Mutex
	key         string
	generation  uint64
	items       []credentialItem
	ready       bool
	nextRefresh time.Time
	pending     chan struct{}
	cancel      context.CancelFunc
	closed      bool
	workers     sync.WaitGroup
}

func (s *Service) credentialAliasKey(ctx context.Context) (string, error) {
	cfg, err := s.rt.LoadConfig(ctx)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(cfg.Collector.CLIProxyURL + "\x00" + cfg.Collector.ManagementKey))
	return hex.EncodeToString(digest[:]), nil
}
func (c *credentialAliasCache) selectKey(key string) {
	if c.key == key {
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.key = key
	c.generation++
	c.items = nil
	c.ready = false
	c.nextRefresh = time.Time{}
	c.pending = nil
	c.cancel = nil
}
func (s *Service) beginCredentialAliasObservation(key string) uint64 {
	c := &s.aliases
	c.mu.Lock()
	defer c.mu.Unlock()
	c.selectKey(key)
	return c.generation
}
func (s *Service) publishCredentialAliases(key string, generation uint64, items []credentialItem) {
	c := &s.aliases
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.key != key || c.generation != generation {
		return
	}
	safe := make([]credentialItem, 0, len(items))
	for _, item := range items {
		safe = append(safe, credentialItem{ID: item.ID, Name: item.Name, AuthIndex: item.AuthIndex, Provider: item.Provider, Account: item.Account, Note: item.Note})
	}
	c.items = safe
	c.ready = true
	c.nextRefresh = time.Now().Add(credentialAliasRefreshInterval)
}

// Retain the last successful inventory while a shared background refresh runs.
// A cold read waits for that same fetch, bounded by the caller and CPA timeout.
func (s *Service) credentialAliasInventory(ctx context.Context) ([]credentialItem, error) {
	key, err := s.credentialAliasKey(ctx)
	if err != nil {
		return nil, err
	}
	c := &s.aliases
	c.mu.Lock()
	c.selectKey(key)
	if c.closed {
		c.mu.Unlock()
		return nil, context.Canceled
	}
	if c.pending == nil && (!c.ready || !time.Now().Before(c.nextRefresh)) {
		done := make(chan struct{})
		c.pending = done
		fetchCtx, cancel := context.WithTimeout(context.Background(), core.CPAManagementTimeout)
		c.cancel = cancel
		generation := c.generation
		c.workers.Add(1)
		go func() {
			defer c.workers.Done()
			defer cancel()
			_, _ = s.credentialInventory(fetchCtx)
			c.mu.Lock()
			if c.key == key && c.pending == done {
				c.pending = nil
				c.cancel = nil
				if c.generation == generation {
					c.nextRefresh = time.Now().Add(credentialAliasRefreshInterval)
				}
			}
			close(done)
			c.mu.Unlock()
		}()
	}
	if c.ready {
		items := c.items
		c.mu.Unlock()
		return items, nil
	}
	done := c.pending
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key != key || !c.ready {
		return nil, nil
	}
	return c.items, nil
}

// A successful Helper edit takes effect immediately and invalidates any older
// inflight observation, so an old network reply cannot resurrect a cleared note.
func (s *Service) credentialAliasChanged(item credentialItem, action string, fields map[string]any) {
	if action != "note" && action != "fields" && action != "delete" && action != "refresh" && action != "import" {
		return
	}
	c := &s.aliases
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.nextRefresh = time.Time{}
	items := make([]credentialItem, 0, len(c.items))
	for _, cached := range c.items {
		if action == "delete" && cached.Name == item.Name {
			continue
		}
		if cached.ID == item.ID {
			if note, present := fields["note"]; present {
				cached.Note = credentialText(note)
			}
		}
		items = append(items, cached)
	}
	c.items = items
}
func (c *credentialAliasCache) close() {
	c.mu.Lock()
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.workers.Wait()
}
