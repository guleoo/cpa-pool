package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-pool/backend/internal/pool"
	backendMigrations "cpa-pool/backend/migrations"

	"github.com/pressly/goose/v3"
)

const (
	DefaultCPAURL     = "http://127.0.0.1:8317"
	DefaultDBFileName = "cpa_pool.sqlite3"
	LegacyDBFileName  = "cpa_helper_next.sqlite3"

	configCacheTTL = 500 * time.Millisecond
)

type CollectorConfig struct {
	Enabled              bool    `json:"enabled"`
	CLIProxyURL          string  `json:"cliaproxy_url"`
	ManagementKey        string  `json:"management_key"`
	QueueName            string  `json:"queue_name"`
	BatchSize            int     `json:"batch_size"`
	PollIntervalSeconds  float64 `json:"poll_interval_seconds"`
	RetryIntervalSeconds float64 `json:"retry_interval_seconds"`
}

type LiteLLMProxyConfig struct {
	Enabled  bool   `json:"enabled"`
	ProxyURL string `json:"proxy_url"`
}

type AppConfig struct {
	UsageRetentionDays int                `json:"usage_retention_days"`
	UsageSnapshotTime  string             `json:"usage_snapshot_time"`
	Collector          CollectorConfig    `json:"collector"`
	LiteLLMProxy       LiteLLMProxyConfig `json:"litellm_proxy"`
	ModelRequestURL    string             `json:"model_request_url"`
	CPAEntryURL        string             `json:"cpa_entry_url"`
	SessionSecret      string             `json:"session_secret"`
}

// Runtime holds shared infrastructure dependencies (SQLite handles, config cache,
// CPA management client state, synchronization locks, and cross-module event hooks)
// used by all control-plane domain modules.
type Runtime struct {
	DB           *sql.DB
	ReadDB       *sql.DB
	DBPath       string
	RepoRoot     string
	DataDir      string
	FrontendDist string
	FrontendFS   fs.FS
	FrontendEnv  bool

	PoolReg *pool.AdapterRegistry
	PoolGW  pool.CPAGateway

	UsageMu       sync.RWMutex
	SnapshotMu    sync.Mutex
	RemoteKeysMu  sync.Mutex
	ProviderMu    sync.Mutex
	CredentialsMu sync.Mutex

	usageRev atomic.Uint64

	cfgCacheMu  sync.RWMutex
	cfgCached   AppConfig
	cfgCachedAt time.Time
	cfgHasCache bool

	cpaVersionMu     sync.RWMutex
	cpaVersion       string
	cpaVersionTarget string
	cpaVersionAt     time.Time

	// Cross-module hooks wired by the app composition root.
	OnConfigSaved      func()
	OnRouterInvalidate func()
	OnRouterDirty      func(ctx context.Context)
	ParseAuthFiles     func(payload []byte) ([]pool.RawAuthFile, error)
}

func (rt *Runtime) ReadConn() *sql.DB {
	if rt.ReadDB != nil {
		return rt.ReadDB
	}
	return rt.DB
}

func (rt *Runtime) BumpUsageRev() {
	rt.usageRev.Add(1)
}

func (rt *Runtime) CurrentUsageRev() uint64 {
	return rt.usageRev.Load()
}

func (rt *Runtime) NotifyRouterInvalidate() {
	if rt.OnRouterInvalidate != nil {
		rt.OnRouterInvalidate()
	}
}

func (rt *Runtime) NotifyRouterDirty(ctx context.Context) {
	if rt.OnRouterDirty != nil {
		rt.OnRouterDirty(ctx)
	}
}

func (rt *Runtime) Adapters() *pool.AdapterRegistry {
	if rt.PoolReg != nil {
		return rt.PoolReg
	}
	return pool.NewDefaultRegistry()
}

func (rt *Runtime) Gateway() pool.CPAGateway {
	if rt.PoolGW != nil {
		return rt.PoolGW
	}
	return &cpaHTTPGateway{rt: rt}
}

func (rt *Runtime) SetPoolGateway(gw pool.CPAGateway) {
	rt.PoolGW = gw
}

func DefaultConfig() (AppConfig, error) {
	secret, err := CreateSecret()
	if err != nil {
		return AppConfig{}, err
	}
	return AppConfig{
		Collector: CollectorConfig{
			Enabled:              false,
			CLIProxyURL:          DefaultCPAURL,
			ManagementKey:        "",
			QueueName:            "usage",
			BatchSize:            100,
			PollIntervalSeconds:  2.0,
			RetryIntervalSeconds: 10.0,
		},
		LiteLLMProxy: LiteLLMProxyConfig{
			Enabled:  false,
			ProxyURL: "",
		},
		UsageRetentionDays: 7,
		UsageSnapshotTime:  "02:00",
		ModelRequestURL:    DefaultCPAURL,
		CPAEntryURL:        "",
		SessionSecret:      secret,
	}, nil
}

func (rt *Runtime) InvalidateConfigCache() {
	rt.cfgCacheMu.Lock()
	rt.cfgHasCache = false
	rt.cfgCacheMu.Unlock()
}

func (rt *Runtime) LoadConfig(ctx context.Context) (AppConfig, error) {
	rt.cfgCacheMu.RLock()
	if rt.cfgHasCache && time.Since(rt.cfgCachedAt) < configCacheTTL {
		cached := rt.cfgCached
		rt.cfgCacheMu.RUnlock()
		return cached, nil
	}
	rt.cfgCacheMu.RUnlock()

	row := rt.ReadConn().QueryRowContext(ctx, `
		SELECT collector_enabled, cliaproxy_url, management_key, queue_name, batch_size,
		       poll_interval_seconds, retry_interval_seconds, litellm_proxy_enabled, litellm_proxy_url,
		       model_request_url, cpa_entry_url, session_secret,
		       usage_retention_days, usage_snapshot_time
		FROM app_settings WHERE id = 1
	`)
	var collectorEnabled, litellmProxyEnabled bool
	var cliaproxyURL, managementKey, queueName, litellmProxyURL, modelRequestURL, cpaEntryURL, sessionSecret string
	var batchSize, usageRetentionDays int
	var usageSnapshotTime string
	var pollInterval, retryInterval float64
	if err := row.Scan(&collectorEnabled, &cliaproxyURL, &managementKey, &queueName, &batchSize, &pollInterval, &retryInterval, &litellmProxyEnabled, &litellmProxyURL, &modelRequestURL, &cpaEntryURL, &sessionSecret, &usageRetentionDays, &usageSnapshotTime); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AppConfig{}, fmt.Errorf("%w: app_settings id=1 is missing; run `cpa-pool migrate`", ErrAppSettingsMissing)
		}
		return AppConfig{}, err
	}
	if strings.TrimSpace(sessionSecret) == "" {
		generated, err := CreateSecret()
		if err != nil {
			return AppConfig{}, err
		}
		sessionSecret = generated
	}
	collectorURL := NonBlank(cliaproxyURL, DefaultCPAURL)
	cfg := AppConfig{
		Collector: CollectorConfig{
			Enabled:              collectorEnabled,
			CLIProxyURL:          collectorURL,
			ManagementKey:        managementKey,
			QueueName:            NonBlank(queueName, "usage"),
			BatchSize:            ClampInt(batchSize, 1, 1000, 100),
			PollIntervalSeconds:  ClampFloat(pollInterval, 0.2, 3600, 2.0),
			RetryIntervalSeconds: ClampFloat(retryInterval, 1, 3600, 10.0),
		},
		LiteLLMProxy: LiteLLMProxyConfig{
			Enabled:  litellmProxyEnabled,
			ProxyURL: strings.TrimSpace(litellmProxyURL),
		},
		UsageRetentionDays: usageRetentionDays,
		UsageSnapshotTime:  usageSnapshotTime,
		ModelRequestURL:    NonBlank(strings.TrimRight(strings.TrimSpace(modelRequestURL), "/"), collectorURL),
		CPAEntryURL:        cpaEntryURL,
		SessionSecret:      sessionSecret,
	}
	rt.cfgCacheMu.Lock()
	rt.cfgCached = cfg
	rt.cfgCachedAt = time.Now()
	rt.cfgHasCache = true
	rt.cfgCacheMu.Unlock()
	return cfg, nil
}

func (rt *Runtime) SaveConfig(ctx context.Context, cfg AppConfig) error {
	_, err := rt.DB.ExecContext(ctx, `
		UPDATE app_settings
		SET collector_enabled = ?, cliaproxy_url = ?, management_key = ?, queue_name = ?,
		    batch_size = ?, poll_interval_seconds = ?, retry_interval_seconds = ?,
		    litellm_proxy_enabled = ?, litellm_proxy_url = ?,
		    model_request_url = ?, cpa_entry_url = ?,
		    session_secret = ?, usage_retention_days = ?, usage_snapshot_time = ?, updated_at = ?
		WHERE id = 1
	`, cfg.Collector.Enabled, strings.TrimRight(strings.TrimSpace(cfg.Collector.CLIProxyURL), "/"), strings.TrimSpace(cfg.Collector.ManagementKey), strings.TrimSpace(cfg.Collector.QueueName), cfg.Collector.BatchSize, cfg.Collector.PollIntervalSeconds, cfg.Collector.RetryIntervalSeconds, cfg.LiteLLMProxy.Enabled, strings.TrimSpace(cfg.LiteLLMProxy.ProxyURL), strings.TrimRight(strings.TrimSpace(cfg.ModelRequestURL), "/"), cfg.CPAEntryURL, cfg.SessionSecret, cfg.UsageRetentionDays, cfg.UsageSnapshotTime, DBTime(time.Now()))
	if err == nil {
		rt.InvalidateConfigCache()
		rt.BumpUsageRev()
		if rt.OnConfigSaved != nil {
			rt.OnConfigSaved()
		}
	}
	return err
}

func (rt *Runtime) RunMigrations(ctx context.Context) error {
	return RunMigrations(ctx, rt.DB)
}

func RunMigrations(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(
		goose.DialectSQLite3,
		db,
		backendMigrations.FS,
		goose.WithLogger(goose.NopLogger()),
	)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

func (rt *Runtime) Readiness(ctx context.Context) (StartupCheck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dbPath := rt.DBPath
	if strings.TrimSpace(dbPath) == "" {
		dbPath = filepath.Join(rt.DataDir, "db", DefaultDBFileName)
	}
	return CheckDatabaseReady(ctx, rt.DB, dbPath)
}

func (rt *Runtime) CloseDB() {
	if rt.ReadDB != nil {
		rt.ReadDB.Close()
	}
	if rt.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = rt.DB.ExecContext(ctx, `PRAGMA optimize`)
		cancel()
		rt.DB.Close()
	}
}
