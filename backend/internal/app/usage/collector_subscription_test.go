package usage

import (
	"cpa-pool/backend/internal/app/core"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type subscriptionFixture struct {
	listener    net.Listener
	mu          sync.Mutex
	connections map[net.Conn]bool
	subscribers map[net.Conn]string
	writes      map[net.Conn]*sync.Mutex
	subscribed  chan string
	workers     sync.WaitGroup
	unsupported bool
	destructive atomic.Int32
}

func newSubscriptionFixture(t *testing.T, unsupported bool) *subscriptionFixture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &subscriptionFixture{listener: listener, connections: map[net.Conn]bool{}, subscribers: map[net.Conn]string{}, writes: map[net.Conn]*sync.Mutex{}, subscribed: make(chan string, 32), unsupported: unsupported}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.connections[conn] = true
			s.writes[conn] = &sync.Mutex{}
			s.mu.Unlock()
			s.workers.Add(1)
			go func() { defer s.workers.Done(); s.handle(conn) }()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		s.mu.Lock()
		for conn := range s.connections {
			conn.Close()
		}
		s.mu.Unlock()
		s.workers.Wait()
	})
	return s
}
func (s *subscriptionFixture) url() string { return "http://" + s.listener.Addr().String() }
func writeSubscriptionFrame(w io.Writer, values ...any) error {
	var out strings.Builder
	fmt.Fprintf(&out, "*%d\r\n", len(values))
	for _, value := range values {
		switch v := value.(type) {
		case int:
			fmt.Fprintf(&out, ":%d\r\n", v)
		case string:
			fmt.Fprintf(&out, "$%d\r\n%s\r\n", len(v), v)
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}
func (s *subscriptionFixture) handle(conn net.Conn) {
	defer conn.Close()
	defer func() {
		s.mu.Lock()
		delete(s.connections, conn)
		delete(s.subscribers, conn)
		delete(s.writes, conn)
		s.mu.Unlock()
	}()
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		return
	}
	if first[0] != '*' {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		if strings.Contains(request.URL.Path, "usage-queue") {
			s.destructive.Add(1)
		}
		body := `{"usage-statistics-enabled":true}`
		fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
		return
	}
	decoder := &collectorRESPClient{reader: reader}
	for {
		frame, err := decoder.readValue()
		if err != nil {
			return
		}
		values, ok := frame.([]any)
		if !ok || len(values) == 0 {
			return
		}
		command, _ := values[0].(string)
		switch strings.ToUpper(command) {
		case "AUTH":
			if len(values) != 2 || values[1] != "fixture-management-key" {
				io.WriteString(conn, "-ERR invalid authentication\r\n")
				return
			}
			io.WriteString(conn, "+OK\r\n")
		case "SUBSCRIBE":
			if s.unsupported {
				io.WriteString(conn, "-ERR unknown command SUBSCRIBE\r\n")
				return
			}
			channel, _ := values[1].(string)
			if err := writeSubscriptionFrame(conn, "subscribe", channel, 1); err != nil {
				return
			}
			s.mu.Lock()
			s.subscribers[conn] = channel
			s.mu.Unlock()
			writeSubscriptionFrame(conn, "message", channel, `{"support_refresh":true}`)
			s.subscribed <- channel
		case "PING":
			if err := writeSubscriptionFrame(conn, "pong", ""); err != nil {
				return
			}
		default:
			if strings.EqualFold(command, "LPOP") || strings.EqualFold(command, "RPOP") {
				s.destructive.Add(1)
			}
			io.WriteString(conn, "-ERR unexpected command\r\n")
		}
	}
}
func (s *subscriptionFixture) publish(channel, payload string) {
	s.mu.Lock()
	type target struct {
		conn net.Conn
		mu   *sync.Mutex
	}
	targets := []target{}
	for conn, c := range s.subscribers {
		if c == channel {
			targets = append(targets, target{conn, s.writes[conn]})
		}
	}
	s.mu.Unlock()
	for _, target := range targets {
		target.mu.Lock()
		target.conn.SetWriteDeadline(time.Now().Add(time.Second))
		writeSubscriptionFrame(target.conn, "message", channel, payload)
		target.mu.Unlock()
	}
}
func (s *subscriptionFixture) disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for conn := range s.subscribers {
		conn.Close()
	}
}
func (s *subscriptionFixture) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subscribers)
}
func awaitSubscription(t *testing.T, s *subscriptionFixture) string {
	t.Helper()
	select {
	case channel := <-s.subscribed:
		return channel
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not connect")
		return ""
	}
}
func waitCollector(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("collector condition did not become true")
}
func newSubscriptionTestApp(t *testing.T, upstream string) (*Service, *CollectorRunner) {
	t.Helper()
	a := newTestUsageService(t)
	_, err := a.rt.DB.Exec(`UPDATE app_settings SET collector_enabled=1,cliaproxy_url=?,management_key='fixture-management-key',queue_name='usage',retry_interval_seconds=1`, upstream)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.InvalidateConfigCache()
	r := NewCollectorRunner(a)
	r.pollInterval = 20 * time.Millisecond
	r.retryInterval = 20 * time.Millisecond
	a.rt.OnConfigSaved = func() { r.signalPending() }
	r.Start()
	t.Cleanup(r.Stop)
	return a, r
}
func usageCount(a *Service) int {
	var n int
	if err := a.rt.DB.QueryRow(`SELECT count(*) FROM usage_records`).Scan(&n); err != nil {
		return -1
	}
	return n
}
func subscriptionPayload(id string) string {
	raw, _ := json.Marshal(map[string]any{"request_id": id, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "provider": "openai", "model": "snapshot-model", "api_key": "sk-snapshot-one", "input_tokens": 1000000, "total_tokens": 1000000})
	return string(raw)
}

func TestCollectorSubscribersEachReceiveBroadcastAndSkipControls(t *testing.T) {
	t.Parallel()
	source := newSubscriptionFixture(t, false)
	a, r := newSubscriptionTestApp(t, source.url())
	b, _ := newSubscriptionTestApp(t, source.url())
	awaitSubscription(t, source)
	awaitSubscription(t, source)
	if usageCount(a) != 0 || usageCount(b) != 0 {
		t.Fatal("control frame was stored as usage")
	}
	source.publish("usage", subscriptionPayload("broadcast-both"))
	waitCollector(t, func() bool { return usageCount(a) == 1 && usageCount(b) == 1 })
	if source.destructive.Load() != 0 {
		t.Fatal("subscriber consumed a destructive queue")
	}
	waitCollector(t, func() bool { files, err := r.spool.list(); return err == nil && len(files) == 0 })
	state, err := a.deps.Auth.CollectorState(context.Background())
	if err != nil || state.RecordsCollected != 1 || state.LastSuccessAt == nil {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

func TestCollectorReconnectsAndAppliesConfigWithoutBlockingStop(t *testing.T) {
	t.Parallel()
	source := newSubscriptionFixture(t, false)
	a, r := newSubscriptionTestApp(t, source.url())
	awaitSubscription(t, source)
	source.disconnect()
	awaitSubscription(t, source)
	if _, err := a.rt.DB.Exec(`UPDATE app_settings SET queue_name='next'`); err != nil {
		t.Fatal(err)
	}
	a.rt.InvalidateConfigCache()
	if channel := awaitSubscription(t, source); channel != "next" {
		t.Fatalf("new channel=%q", channel)
	}
	source.publish("next", subscriptionPayload("new-channel"))
	waitCollector(t, func() bool { return usageCount(a) == 1 })
	if _, err := a.rt.DB.Exec(`UPDATE app_settings SET collector_enabled=0`); err != nil {
		t.Fatal(err)
	}
	a.rt.InvalidateConfigCache()
	waitCollector(t, func() bool { return !r.enabled.Load() && source.count() == 0 })
	payload := []byte(subscriptionPayload("disabled-pending"))
	if err := r.spool.put(payload); err != nil {
		t.Fatal(err)
	}
	r.signalPending()
	r.drainPending(context.Background(), core.CollectorConfig{Enabled: false}, newPendingUsageAttempts())
	if usageCount(a) != 1 {
		t.Fatal("disabled collector continued ingesting")
	}
	if _, err := a.rt.DB.Exec(`UPDATE app_settings SET collector_enabled=1`); err != nil {
		t.Fatal(err)
	}
	a.rt.InvalidateConfigCache()
	awaitSubscription(t, source)
	waitCollector(t, func() bool { return usageCount(a) == 2 })
	// Holding the shared mutex must not prevent cancellation of a writer.
	a.rt.UsageMu.Lock()
	defer a.rt.UsageMu.Unlock()
	if err := r.spool.put([]byte(subscriptionPayload("stop-pending"))); err != nil {
		t.Fatal(err)
	}
	r.signalPending()
	stopped := make(chan struct{})
	go func() { r.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop waited on subscription or usage lock")
	}
	files, err := r.spool.list()
	if err != nil || len(files) == 0 {
		t.Fatalf("stopped pending files=%v err=%v", files, err)
	}
}

func TestCollectorUnsupportedSubscribeNeverFallsBackToPop(t *testing.T) {
	t.Parallel()
	source := newSubscriptionFixture(t, true)
	a, _ := newSubscriptionTestApp(t, source.url())
	waitCollector(t, func() bool {
		state, err := a.deps.Auth.CollectorState(context.Background())
		return err == nil && state.LastError != nil && strings.Contains(*state.LastError, "SUBSCRIBE")
	})
	if source.destructive.Load() != 0 {
		t.Fatal("unsupported subscription fell back to a destructive queue")
	}
}

func TestCollectorStorageFailureRetriesBeforeDatabaseInsert(t *testing.T) {
	t.Parallel()
	source := newSubscriptionFixture(t, false)
	a, r := newSubscriptionTestApp(t, source.url())
	awaitSubscription(t, source)
	parked := r.spool.dir + "-parked"
	if err := os.Rename(r.spool.dir, parked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.spool.dir, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	source.publish("usage", subscriptionPayload("disk-retry"))
	waitCollector(t, func() bool {
		state, err := a.deps.Auth.CollectorState(context.Background())
		return err == nil && state.LastError != nil && strings.Contains(*state.LastError, "storage")
	})
	if usageCount(a) != 0 {
		t.Fatal("database insert preceded durable inbox")
	}
	if err := os.Remove(r.spool.dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(parked, r.spool.dir); err != nil {
		t.Fatal(err)
	}
	waitCollector(t, func() bool { return usageCount(a) == 1 })
	waitCollector(t, func() bool {
		state, err := a.deps.Auth.CollectorState(context.Background())
		return err == nil && state.LastError == nil
	})
}


func TestCollectorSpoolRecoversAtomicTemporaryAndPreservesInvalid(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	r := NewCollectorRunner(a)
	r.enabled.Store(true)
	if err := r.spool.prepare(); err != nil {
		t.Fatal(err)
	}
	complete := []byte(subscriptionPayload("recover-temporary"))
	if err := os.WriteFile(filepath.Join(r.spool.dir, ".receiving-complete"), complete, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.spool.dir, ".receiving-partial"), []byte(`{"timestamp":`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.spool.prepare(); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(r.spool.dir)
	if info.Mode().Perm() != 0700 {
		t.Fatalf("directory mode=%v", info.Mode().Perm())
	}
	files, _ := r.spool.list()
	for _, file := range files {
		info, _ := os.Stat(file)
		if info.Mode().Perm() != 0600 {
			t.Fatalf("payload mode=%v", info.Mode().Perm())
		}
	}
	r.drainPending(context.Background(), core.CollectorConfig{Enabled: true}, newPendingUsageAttempts())
	files, _ = r.spool.list()
	if usageCount(a) != 1 || len(files) != 1 {
		t.Fatalf("invalid partial must remain without fake usage: rows=%d pending=%d", usageCount(a), len(files))
	}
}

func TestCollectorTLSDoesNotSkipCertificateValidation(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	client, err := dialCollectorSubscription(context.Background(), server.URL)
	if client != nil {
		client.Close()
	}
	if err == nil {
		t.Fatal("untrusted TLS certificate was accepted")
	}
}

func TestCollectorRetryRespondsToConfigChange(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	r := NewCollectorRunner(a)
	r.pollInterval = 20 * time.Millisecond
	cfg, err := a.rt.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { done <- r.waitSubscriptionRetry(ctx, cfg.Collector, 30*time.Second) }()
	if _, err := a.rt.DB.Exec(`UPDATE app_settings SET queue_name='changed-during-backoff'`); err != nil {
		t.Fatal(err)
	}
	a.rt.InvalidateConfigCache()
	select {
	case stopped := <-done:
		if stopped {
			t.Fatal("configuration change was treated as stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("configuration change waited for full retry backoff")
	}
}
