package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"

	"cpa-pool/backend/internal/app/core"
)

type ManagedCPASyncRequest struct {
	Host            string
	Port            int
	PreserveCPAURL  bool
	PreserveMgmtKey bool
}

type ManagedCPASyncResult struct {
	CLIProxyURL         string
	ManagementKey       string
	ManagementKeyNew    bool
	SyncToken           string
	RulesURL            string
	DefaultAllowUnbound bool
	DataDir             string
	RepoRoot            string
}

// ResolveRuntimePaths exposes the resolved runtime directories for CLI subcommands.
func ResolveRuntimePaths() (RuntimePaths, error) {
	return core.ResolveRuntimePaths()
}

// EnsureManagedCPASync migrates the database if necessary, ensures a CPA management key
// and router sync token exist, updates cpa-pool's CPA connection settings, and returns
// the values required to configure the managed CPA instance and cpa-pool-router plugin.
func EnsureManagedCPASync(ctx context.Context, req ManagedCPASyncRequest) (ManagedCPASyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := core.ResolveRuntimePaths()
	if err != nil {
		return ManagedCPASyncResult{}, err
	}
	a, err := NewWithOptions(ctx, NewOptions{
		Migrate:         true,
		StartBackground: false,
	})
	if err != nil {
		return ManagedCPASyncResult{}, err
	}
	defer a.Close()

	cfg, err := a.rt.LoadConfig(ctx)
	if err != nil {
		return ManagedCPASyncResult{}, err
	}

	cpaURL := buildLocalCPAURL(req.Host, req.Port)
	cfgChanged := false
	if !req.PreserveCPAURL && cpaURL != "" && cfg.Collector.CLIProxyURL != cpaURL {
		cfg.Collector.CLIProxyURL = cpaURL
		cfgChanged = true
	}
	if strings.TrimSpace(cfg.ModelRequestURL) == "" && cpaURL != "" {
		cfg.ModelRequestURL = cpaURL
		cfgChanged = true
	}
	if strings.TrimSpace(cfg.CPAEntryURL) == "" && cpaURL != "" {
		cfg.CPAEntryURL = cpaURL + "/management.html"
		cfgChanged = true
	}

	mgmtKeyNew := false
	if strings.TrimSpace(cfg.Collector.ManagementKey) == "" && !req.PreserveMgmtKey {
		secret, err := core.CreateSecret()
		if err != nil {
			return ManagedCPASyncResult{}, fmt.Errorf("generate management key: %w", err)
		}
		cfg.Collector.ManagementKey = secret
		mgmtKeyNew = true
		cfgChanged = true
	}
	if !cfg.Collector.Enabled {
		cfg.Collector.Enabled = true
		cfgChanged = true
	}
	if cfgChanged {
		if err := a.rt.SaveConfig(ctx, cfg); err != nil {
			return ManagedCPASyncResult{}, err
		}
	}

	routerSettings, err := a.plansSvc.EnsureRouterSyncSettings(ctx)
	if err != nil {
		return ManagedCPASyncResult{}, err
	}

	return ManagedCPASyncResult{
		CLIProxyURL:         cfg.Collector.CLIProxyURL,
		ManagementKey:       cfg.Collector.ManagementKey,
		ManagementKeyNew:    mgmtKeyNew,
		SyncToken:           routerSettings.SyncToken,
		RulesURL:            defaultInternalRouterRulesURL(),
		DefaultAllowUnbound: routerSettings.DefaultAllowUnbound,
		DataDir:             paths.DataDir,
		RepoRoot:            paths.RepoRoot,
	}, nil
}

// ReadManagedCPASettings reads existing CPA connection and router sync credentials
// from cpa-pool's database without modifying configuration.
func ReadManagedCPASettings(ctx context.Context) (ManagedCPASyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := core.ResolveRuntimePaths()
	if err != nil {
		return ManagedCPASyncResult{}, err
	}
	if _, err := os.Stat(paths.DBPath); err != nil {
		return ManagedCPASyncResult{
			RulesURL: defaultInternalRouterRulesURL(),
			DataDir:  paths.DataDir,
			RepoRoot: paths.RepoRoot,
		}, nil
	}
	a, err := NewWithOptions(ctx, NewOptions{
		Migrate:         false,
		RequireReady:    false,
		StartBackground: false,
	})
	if err != nil {
		return ManagedCPASyncResult{
			RulesURL: defaultInternalRouterRulesURL(),
			DataDir:  paths.DataDir,
			RepoRoot: paths.RepoRoot,
		}, nil
	}
	defer a.Close()

	cfg, err := a.rt.LoadConfig(ctx)
	if err != nil {
		return ManagedCPASyncResult{}, err
	}
	routerSettings, _ := a.plansSvc.EnsureRouterSyncSettings(ctx)
	return ManagedCPASyncResult{
		CLIProxyURL:         cfg.Collector.CLIProxyURL,
		ManagementKey:       cfg.Collector.ManagementKey,
		SyncToken:           routerSettings.SyncToken,
		RulesURL:            defaultInternalRouterRulesURL(),
		DefaultAllowUnbound: routerSettings.DefaultAllowUnbound,
		DataDir:             paths.DataDir,
		RepoRoot:            paths.RepoRoot,
	}, nil
}

func buildLocalCPAURL(host string, port int) string {
	if port <= 0 {
		port = 8317
	}
	h := strings.TrimSpace(host)
	if h == "" || h == "0.0.0.0" || h == "::" || h == "[::]" {
		h = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s", net.JoinHostPort(h, fmt.Sprintf("%d", port)))
}

func defaultInternalRouterRulesURL() string {
	addr := core.EnvWithFallbacks("CPA_POOL_ADDR", "CPA_HELPER_NEXT_ADDR", "CPA_HELPER_ADDR")
	if addr == "" {
		addr = ":18317"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return "http://127.0.0.1:18317/api/internal/router-rules"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s/api/internal/router-rules", net.JoinHostPort(host, port))
}
