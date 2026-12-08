package cpamanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakeServiceManager struct {
	backend    string
	installed  bool
	running    bool
	installs   int
	uninstalls int
	starts     int
	stops      int
	restarts   int
}

func (f *fakeServiceManager) Backend() string { return f.backend }
func (f *fakeServiceManager) Install(_ context.Context) error {
	f.installed = true
	f.installs++
	return nil
}
func (f *fakeServiceManager) Uninstall(_ context.Context) error {
	f.installed = false
	f.running = false
	f.uninstalls++
	return nil
}
func (f *fakeServiceManager) Start(_ context.Context) error {
	f.running = true
	f.starts++
	return nil
}
func (f *fakeServiceManager) Stop(_ context.Context) error {
	f.running = false
	f.stops++
	return nil
}
func (f *fakeServiceManager) Restart(_ context.Context) error {
	f.running = true
	f.restarts++
	return nil
}
func (f *fakeServiceManager) Status(_ context.Context) (ServiceStatus, error) {
	return ServiceStatus{
		Installed: f.installed,
		Enabled:   f.installed,
		Running:   f.running,
		PID:       4242,
		Detail:    "fake-service",
	}, nil
}

func makeFakeCPAScript(version string) []byte {
	return []byte("#!/bin/sh\necho 'CLIProxyAPI Version: " + version + ", Commit: deadbeef, BuiltAt: 2026-11-28T00:00:00Z'\n")
}

// makeTarGzFiles builds a tar.gz with the given name/content pairs.
func makeTarGzFiles(t *testing.T, files ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o755, Size: int64(len(f[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseCPAVersionOutput(t *testing.T) {
	raw := "CLIProxyAPI Version: 8.1.4, Commit: 38fe9295, BuiltAt: 2026-11-25T14:02:50Z\nUsage of cli-proxy-api"
	if got := ParseCPAVersionOutput(raw); got != "8.1.4" {
		t.Fatalf("ParseCPAVersionOutput() = %q, want %q", got, "8.1.4")
	}
}

func TestMatchReleaseAssetExcludesNoPluginBuilds(t *testing.T) {
	// Put *_no-plugin.tar.gz BEFORE the standard plugin-capable build to ensure
	// matchReleaseAsset never depends on GitHub API asset ordering.
	assets := []githubAsset{
		{Name: "CLIProxyAPI_8.1.18_linux_amd64_no-plugin.tar.gz", BrowserDownloadURL: "https://example.invalid/linux-amd64-no-plugin.tar.gz"},
		{Name: "CLIProxyAPI_8.1.18_linux_amd64.tar.gz", BrowserDownloadURL: "https://example.invalid/linux-amd64.tar.gz"},
		{Name: "CLIProxyAPI_8.1.18_linux_aarch64_no-plugin.tar.gz", BrowserDownloadURL: "https://example.invalid/linux-arm64-no-plugin.tar.gz"},
		{Name: "CLIProxyAPI_8.1.18_linux_aarch64.tar.gz", BrowserDownloadURL: "https://example.invalid/linux-arm64.tar.gz"},
		{Name: "CLIProxyAPI_8.1.18_freebsd_aarch64_no-plugin.tar.gz", BrowserDownloadURL: "https://example.invalid/freebsd-arm64-no-plugin.tar.gz"},
	}
	if got := matchReleaseAsset(assets, "linux", "amd64"); got != "https://example.invalid/linux-amd64.tar.gz" {
		t.Fatalf("linux/amd64 asset = %q, want plugin-capable build", got)
	}
	if got := matchReleaseAsset(assets, "linux", "arm64"); got != "https://example.invalid/linux-arm64.tar.gz" {
		t.Fatalf("linux/arm64 asset = %q, want plugin-capable build", got)
	}
	if got := matchReleaseAsset(assets, "freebsd", "arm64"); got != "" {
		t.Fatalf("freebsd/arm64 asset = %q, want empty when only no-plugin build exists", got)
	}
}

func TestEnsureCPAConfigCreateAndPreserveUserSections(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	created, err := EnsureCPAConfig(cfgPath, CPAConfigParams{
		Host:                "0.0.0.0",
		Port:                8317,
		PluginsDir:          filepath.Join(dir, "plugins"),
		AuthsDir:            filepath.Join(dir, "auths"),
		ManagementKey:       "initial-secret",
		RulesURL:            "http://127.0.0.1:18317/api/internal/router-rules",
		SyncToken:           "sync-tok-1",
		DefaultAllowUnbound: false,
	})
	if err != nil {
		t.Fatalf("EnsureCPAConfig create failed: %v", err)
	}
	if !created {
		t.Fatal("expected created=true on first write")
	}

	// Simulate CPA hashing secret-key and user adding api-keys section.
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	augmented := strings.Replace(string(raw), "initial-secret", "$2a$10$existinghash", 1) +
		"\napi-keys:\n  openai-compatibility:\n    - name: custom-provider\n      base-url: https://example.com/v1\n"
	if err := os.WriteFile(cfgPath, []byte(augmented), 0o600); err != nil {
		t.Fatal(err)
	}

	// Re-run setup with new port and new sync token: existing bcrypt secret-key and api-keys must stay intact!
	created, err = EnsureCPAConfig(cfgPath, CPAConfigParams{
		Host:                "127.0.0.1",
		Port:                9317,
		PluginsDir:          filepath.Join(dir, "plugins"),
		AuthsDir:            filepath.Join(dir, "auths"),
		ManagementKey:       "should-not-overwrite",
		RulesURL:            "http://127.0.0.1:18317/api/internal/router-rules",
		SyncToken:           "sync-tok-2",
		DefaultAllowUnbound: true,
	})
	if err != nil {
		t.Fatalf("EnsureCPAConfig update failed: %v", err)
	}
	if created {
		t.Fatal("expected created=false on update")
	}

	updatedRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updatedRaw)
	if !strings.Contains(text, "$2a$10$existinghash") {
		t.Fatalf("existing hashed secret-key was overwritten:\n%s", text)
	}
	if !strings.Contains(text, "custom-provider") {
		t.Fatalf("existing api-keys section was lost:\n%s", text)
	}
	if !strings.Contains(text, "sync-tok-2") {
		t.Fatalf("sync_token not updated:\n%s", text)
	}
	host, port, ok := ReadHostPortFromConfig(cfgPath)
	if !ok || host != "127.0.0.1" || port != 9317 {
		t.Fatalf("ReadHostPortFromConfig() = (%q, %d, %v), want (127.0.0.1, 9317, true)", host, port, ok)
	}
}

func TestSetupDownloadAndVersionPromptFlow(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Put a bundled dummy plugin next to cpa-pool executable.
	pluginFile := filepath.Join(exeDir, PluginFileNameForOS("linux"))
	if err := os.WriteFile(pluginFile, []byte("fake-so-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	tar814 := makeTarGz(t, "cli-proxy-api", makeFakeCPAScript(RecommendedCPAVersion))
	tar820 := makeTarGz(t, "cli-proxy-api", makeFakeCPAScript("8.2.0"))

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/router-for-me/CLIProxyAPI/releases/tags/v" + RecommendedCPAVersion:
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v" + RecommendedCPAVersion,
				Assets: []githubAsset{{
					Name:               "CLIProxyAPI_" + RecommendedCPAVersion + "_linux_amd64.tar.gz",
					BrowserDownloadURL: server.URL + "/dl/" + RecommendedCPAVersion + ".tar.gz",
				}},
			})
		case "/repos/router-for-me/CLIProxyAPI/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v8.2.0",
				Assets: []githubAsset{{
					Name:               "CLIProxyAPI_8.2.0_linux_amd64.tar.gz",
					BrowserDownloadURL: server.URL + "/dl/8.2.0.tar.gz",
				}},
			})
		case "/dl/" + RecommendedCPAVersion + ".tar.gz":
			_, _ = w.Write(tar814)
		case "/dl/8.2.0.tar.gz":
			_, _ = w.Write(tar820)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	fakeSvc := &fakeServiceManager{backend: "fake"}
	var stdout bytes.Buffer
	mgr := &Manager{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		HTTPClient:    server.Client(),
		Service:       fakeSvc,
		ExecPath:      filepath.Join(exeDir, "cpa-pool"),
		GOOS:          "linux",
		GOARCH:        "amd64",
		GitHubAPIBase: server.URL,
		GitHubBase:    server.URL,
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}

	// 1. Fresh setup with default dir (<exeDir>/cpa), -h 0.0.0.0, -p 8317
	if err := mgr.RunCLI(context.Background(), []string{"setup", "-h", "0.0.0.0", "-p", "8317"}); err != nil {
		t.Fatalf("setup failed: %v\noutput:\n%s", err, stdout.String())
	}
	cpaDir := filepath.Join(exeDir, "cpa")
	ver, err := DetectInstalledCPAVersion(context.Background(), filepath.Join(cpaDir, "cli-proxy-api"))
	if err != nil || ver != RecommendedCPAVersion {
		t.Fatalf("installed version = %q (err=%v), want %q", ver, err, RecommendedCPAVersion)
	}
	if !fakeSvc.installed || !fakeSvc.running {
		t.Fatalf("expected service installed & running, got installed=%v running=%v", fakeSvc.installed, fakeSvc.running)
	}
	if _, err := os.Stat(filepath.Join(cpaDir, "plugins", PluginFileNameForOS("linux"))); err != nil {
		t.Fatalf("plugin not installed: %v", err)
	}

	// 2. Update to latest (`update lts`) -> should stop, replace with 8.2.0, and restart!
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"update", "lts"}); err != nil {
		t.Fatalf("update lts failed: %v\noutput:\n%s", err, stdout.String())
	}
	ver, err = DetectInstalledCPAVersion(context.Background(), filepath.Join(cpaDir, "cli-proxy-api"))
	if err != nil || ver != "8.2.0" {
		t.Fatalf("after update lts version = %q (err=%v), want 8.2.0", ver, err)
	}
	if fakeSvc.stops == 0 || !fakeSvc.running {
		t.Fatalf("expected service stop + restart during update, stops=%d running=%v", fakeSvc.stops, fakeSvc.running)
	}

	// 3. Re-run setup when non-recommended version (8.2.0) is installed; answer "n" -> keeps 8.2.0
	stdout.Reset()
	mgr.Stdin = strings.NewReader("n\n")
	if err := mgr.RunCLI(context.Background(), []string{"setup"}); err != nil {
		t.Fatalf("setup with keep prompt failed: %v", err)
	}
	ver, _ = DetectInstalledCPAVersion(context.Background(), filepath.Join(cpaDir, "cli-proxy-api"))
	if ver != "8.2.0" {
		t.Fatalf("expected version 8.2.0 to be kept when answering n, got %q", ver)
	}

	// 4. Re-run setup and answer "y" -> switches back to RecommendedCPAVersion
	stdout.Reset()
	mgr.Stdin = strings.NewReader("y\n")
	if err := mgr.RunCLI(context.Background(), []string{"setup"}); err != nil {
		t.Fatalf("setup with replace prompt failed: %v", err)
	}
	ver, _ = DetectInstalledCPAVersion(context.Background(), filepath.Join(cpaDir, "cli-proxy-api"))
	if ver != RecommendedCPAVersion {
		t.Fatalf("expected version %q when answering y, got %q", RecommendedCPAVersion, ver)
	}

	// 5. Lifecycle commands: stop, start, restart, status, install plugin, update default
	for _, cmd := range [][]string{
		{"status"},
		{"stop"},
		{"start"},
		{"restart"},
		{"install", "plugin"},
		{"update", "default"},
		{"update", "-v", RecommendedCPAVersion},
	} {
		stdout.Reset()
		if err := mgr.RunCLI(context.Background(), cmd); err != nil {
			t.Fatalf("command %v failed: %v\noutput:\n%s", cmd, err, stdout.String())
		}
	}
}

func TestExtractWindowsZipArchive(t *testing.T) {
	tmp := t.TempDir()
	zipBytes := makeZip(t, "CLIProxyAPI/cli-proxy-api.exe", []byte("MZ-fake-pe"))
	zipPath := filepath.Join(tmp, "download.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	binPath, err := extractCPABinary(zipPath, "zip", "windows", tmp)
	if err != nil {
		t.Fatalf("extractCPABinary(zip, windows) failed: %v", err)
	}
	raw, err := os.ReadFile(binPath)
	if err != nil || string(raw) != "MZ-fake-pe" {
		t.Fatalf("extracted content = %q (err=%v), want MZ-fake-pe", string(raw), err)
	}
}

func TestCPAInstallServiceAndUninstallLifecycle(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "bin")
	cpaDir := filepath.Join(exeDir, "cpa")
	if err := os.MkdirAll(cpaDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fakeSvc := &fakeServiceManager{backend: "fake"}
	var stdout bytes.Buffer
	mgr := &Manager{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		Service:       fakeSvc,
		ExecPath:      filepath.Join(exeDir, "cpa-pool"),
		GOOS:          "linux",
		GOARCH:        "amd64",
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}

	// Preflight must fail when CPA binary does not exist.
	if err := mgr.RunCLI(context.Background(), []string{"install", "service"}); err == nil {
		t.Fatalf("expected cpa install service to fail when binary missing, output:\n%s", stdout.String())
	}

	// Create binary and config.yaml.
	if err := os.WriteFile(filepath.Join(cpaDir, "cli-proxy-api"), makeFakeCPAScript(RecommendedCPAVersion), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureCPAConfig(filepath.Join(cpaDir, "config.yaml"), CPAConfigParams{
		Host: "127.0.0.1",
		Port: 8317,
	}); err != nil {
		t.Fatal(err)
	}

	// Starting before installing service must fail preflight.
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"start"}); err == nil {
		t.Fatalf("expected cpa start to fail when service not installed, output:\n%s", stdout.String())
	}

	// Install service -> Start -> Uninstall (both `cpa uninstall` and `cpa uninstall service`).
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"install", "service"}); err != nil {
		t.Fatalf("cpa install service failed: %v\n%s", err, stdout.String())
	}
	if !fakeSvc.installed || fakeSvc.installs != 1 {
		t.Fatalf("expected service installed once, got installed=%v installs=%d", fakeSvc.installed, fakeSvc.installs)
	}
	if !strings.Contains(stdout.String(), "[4/4]") {
		t.Fatalf("expected concise step progress output, got:\n%s", stdout.String())
	}

	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"start"}); err != nil {
		t.Fatalf("cpa start failed: %v\n%s", err, stdout.String())
	}
	if !fakeSvc.running {
		t.Fatal("expected service running after start")
	}

	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"uninstall"}); err != nil {
		t.Fatalf("cpa uninstall failed: %v\n%s", err, stdout.String())
	}
	if fakeSvc.installed || fakeSvc.running || fakeSvc.stops != 1 || fakeSvc.uninstalls != 1 {
		t.Fatalf("unexpected state after uninstall: installed=%v running=%v stops=%d uninstalls=%d",
			fakeSvc.installed, fakeSvc.running, fakeSvc.stops, fakeSvc.uninstalls)
	}

	// Re-install and test `cpa uninstall service` alias.
	if err := mgr.RunCLI(context.Background(), []string{"install", "service"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"uninstall", "service"}); err != nil {
		t.Fatalf("cpa uninstall service failed: %v\n%s", err, stdout.String())
	}
	if fakeSvc.installed || fakeSvc.uninstalls != 2 {
		t.Fatalf("expected second uninstall to succeed, installed=%v uninstalls=%d", fakeSvc.installed, fakeSvc.uninstalls)
	}
}

func TestPoolServiceLifecycleAndSelfUpdate(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "app")
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, "cpa-pool")
	if err := os.WriteFile(exePath, []byte("old-cpa-pool-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	prevVersion := CurrentPoolVersion
	prevRepo := DefaultPoolRepo
	CurrentPoolVersion = "0.1.1"
	DefaultPoolRepo = "test-owner/cpa-pool"
	t.Cleanup(func() {
		CurrentPoolVersion = prevVersion
		DefaultPoolRepo = prevRepo
	})

	tar020 := makeTarGz(t, "cpa-pool", []byte("cpa-pool-binary-0.2.0"))
	tar030 := makeTarGz(t, "cpa-pool", []byte("cpa-pool-binary-0.3.0"))

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test-owner/cpa-pool/releases/tags/v0.2.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubAsset{{
					Name:               "cpa-pool_v0.2.0_linux_amd64.tar.gz",
					BrowserDownloadURL: server.URL + "/dl/cpa-pool-0.2.0.tar.gz",
				}},
			})
		case "/repos/test-owner/cpa-pool/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.3.0",
				Assets: []githubAsset{
					{
						Name:               "cpa-pool-router_v0.3.0_linux_amd64.tar.gz",
						BrowserDownloadURL: server.URL + "/dl/router-should-be-ignored.tar.gz",
					},
					{
						Name:               "cpa-pool_v0.3.0_linux_amd64.tar.gz",
						BrowserDownloadURL: server.URL + "/dl/cpa-pool-0.3.0.tar.gz",
					},
				},
			})
		case "/dl/cpa-pool-0.2.0.tar.gz":
			_, _ = w.Write(tar020)
		case "/dl/cpa-pool-0.3.0.tar.gz":
			_, _ = w.Write(tar030)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	fakeSvc := &fakeServiceManager{backend: "fake"}
	var stdout bytes.Buffer
	mgr := &Manager{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		HTTPClient:    server.Client(),
		Service:       fakeSvc,
		ExecPath:      exePath,
		GOOS:          "linux",
		GOARCH:        "amd64",
		GitHubAPIBase: server.URL,
		GitHubBase:    server.URL,
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}

	// Start before install service must fail preflight.
	if err := mgr.StartPoolService(context.Background()); err == nil {
		t.Fatalf("expected StartPoolService to fail before install, output:\n%s", stdout.String())
	}

	// Install service.
	stdout.Reset()
	if err := mgr.RunPoolInstallCLI(context.Background(), []string{"service", "-addr", "127.0.0.1:18399", "-data-dir", dataDir}); err != nil {
		t.Fatalf("install service failed: %v\n%s", err, stdout.String())
	}
	if !fakeSvc.installed || fakeSvc.installs != 1 {
		t.Fatalf("expected pool service installed, installed=%v installs=%d", fakeSvc.installed, fakeSvc.installs)
	}

	// Start -> Status -> Restart.
	if err := mgr.StartPoolService(context.Background()); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	if !fakeSvc.running {
		t.Fatal("expected pool service running")
	}
	if err := mgr.RestartPoolService(context.Background()); err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if fakeSvc.restarts != 1 {
		t.Fatalf("expected 1 restart, got %d", fakeSvc.restarts)
	}

	// Self-update to specific version (`update -v 0.2.0`) while service is running: must pause, replace, restart!
	stdout.Reset()
	if err := mgr.RunPoolUpdateCLI(context.Background(), []string{"-v", "0.2.0"}); err != nil {
		t.Fatalf("update -v 0.2.0 failed: %v\n%s", err, stdout.String())
	}
	gotBin, err := os.ReadFile(exePath)
	if err != nil || string(gotBin) != "cpa-pool-binary-0.2.0" {
		t.Fatalf("after update -v 0.2.0 binary = %q (err=%v)", string(gotBin), err)
	}
	if fakeSvc.stops == 0 || !fakeSvc.running {
		t.Fatalf("expected service paused & resumed during update, stops=%d running=%v", fakeSvc.stops, fakeSvc.running)
	}

	// Self-update to latest (`update lts`): ignores router asset and picks cpa-pool archive.
	stdout.Reset()
	if err := mgr.RunPoolUpdateCLI(context.Background(), []string{"lts"}); err != nil {
		t.Fatalf("update lts failed: %v\n%s", err, stdout.String())
	}
	gotBin, err = os.ReadFile(exePath)
	if err != nil || string(gotBin) != "cpa-pool-binary-0.3.0" {
		t.Fatalf("after update lts binary = %q (err=%v)", string(gotBin), err)
	}

	// Stop -> Uninstall service.
	if err := mgr.StopPoolService(context.Background()); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	if fakeSvc.running {
		t.Fatal("expected pool service stopped")
	}
	stdout.Reset()
	if err := mgr.RunPoolUninstallCLI(context.Background(), []string{"service"}); err != nil {
		t.Fatalf("uninstall service failed: %v\n%s", err, stdout.String())
	}
	if fakeSvc.installed || fakeSvc.uninstalls != 1 {
		t.Fatalf("expected pool service uninstalled, installed=%v uninstalls=%d", fakeSvc.installed, fakeSvc.uninstalls)
	}
}

func TestExtractWindowsPoolZipArchive(t *testing.T) {
	tmp := t.TempDir()
	zipBytes := makeZip(t, "cpa-pool/cpa-pool.exe", []byte("MZ-pool-pe"))
	zipPath := filepath.Join(tmp, "download.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	binPath, err := extractPoolBinary(zipPath, "zip", "windows", tmp)
	if err != nil {
		t.Fatalf("extractPoolBinary(zip, windows) failed: %v", err)
	}
	raw, err := os.ReadFile(binPath)
	if err != nil || string(raw) != "MZ-pool-pe" {
		t.Fatalf("extracted content = %q (err=%v), want MZ-pool-pe", string(raw), err)
	}
}

func TestNormalizeAndDetectSystemLang(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"zh_CN.UTF-8", LangZH},
		{"zh-Hans-CN", LangZH},
		{"zh_TW.UTF-8", LangZH},
		{"zh_CN:en_US", LangZH},
		{"en_US.UTF-8", LangEN},
		{"en-GB", LangEN},
		{"ja_JP.UTF-8", LangEN},
		{"C.UTF-8", ""},
		{"POSIX", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeLang(tc.raw); got != tc.want {
			t.Fatalf("NormalizeLang(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	t.Setenv("CPA_POOL_LANG", "")
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("LC_MESSAGES", "en_US.UTF-8")
	t.Setenv("LANG", "en_US.UTF-8")
	t.Setenv("LANGUAGE", "en_US")
	if got := DetectSystemLang(); got != LangZH {
		t.Fatalf("DetectSystemLang() with LC_ALL=zh_CN.UTF-8 = %q, want %q", got, LangZH)
	}

	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "en_US.UTF-8")
	if got := DetectSystemLang(); got != LangEN {
		t.Fatalf("DetectSystemLang() with LANG=en_US.UTF-8 = %q, want %q", got, LangEN)
	}

	// Non-Chinese / non-English locale falls back to English (only zh & en supported).
	t.Setenv("LANG", "fr_FR.UTF-8")
	if got := DetectSystemLang(); got != LangEN {
		t.Fatalf("DetectSystemLang() with LANG=fr_FR.UTF-8 = %q, want %q", got, LangEN)
	}

	// Explicit CPA_POOL_LANG overrides system locale.
	t.Setenv("CPA_POOL_LANG", "zh")
	if got := DetectSystemLang(); got != LangZH {
		t.Fatalf("DetectSystemLang() with CPA_POOL_LANG=zh = %q, want %q", got, LangZH)
	}
}

func TestBilingualCLIOutput(t *testing.T) {
	tmp := t.TempDir()
	exePath := filepath.Join(tmp, "cpa-pool")
	if err := os.WriteFile(exePath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(tmp, "data")

	// English output
	fakeEN := &fakeServiceManager{backend: "fake"}
	var outEN bytes.Buffer
	mgrEN := &Manager{
		Stdout:        &outEN,
		Service:       fakeEN,
		ExecPath:      exePath,
		GOOS:          "linux",
		GOARCH:        "amd64",
		Lang:          LangEN,
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}
	if err := mgrEN.InstallPoolService(context.Background(), PoolInstallOptions{Addr: "127.0.0.1:18391", DataDir: dataDir}); err != nil {
		t.Fatalf("EN install failed: %v", err)
	}
	if err := mgrEN.StopPoolService(context.Background()); err != nil {
		t.Fatalf("EN stop failed: %v", err)
	}
	enText := outEN.String()
	for _, want := range []string{"Checking binary and runtime config", "SKIP (already stopped)", "Registering cpa-pool OS service"} {
		if !strings.Contains(enText, want) {
			t.Fatalf("English output missing %q:\n%s", want, enText)
		}
	}

	// Simplified Chinese output
	fakeZH := &fakeServiceManager{backend: "fake"}
	var outZH bytes.Buffer
	mgrZH := &Manager{
		Stdout:        &outZH,
		Service:       fakeZH,
		ExecPath:      exePath,
		GOOS:          "linux",
		GOARCH:        "amd64",
		Lang:          LangZH,
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}
	if err := mgrZH.InstallPoolService(context.Background(), PoolInstallOptions{Addr: "127.0.0.1:18391", DataDir: dataDir}); err != nil {
		t.Fatalf("ZH install failed: %v", err)
	}
	if err := mgrZH.StopPoolService(context.Background()); err != nil {
		t.Fatalf("ZH stop failed: %v", err)
	}
	zhText := outZH.String()
	for _, want := range []string{"检查程序与运行配置", "跳过 (已处于停止状态)", "注册 cpa-pool 系统服务"} {
		if !strings.Contains(zhText, want) {
			t.Fatalf("Chinese output missing %q:\n%s", want, zhText)
		}
	}
}

func TestCPAVersionCommandBilingual(t *testing.T) {
	tmp := t.TempDir()
	cpaDir := filepath.Join(tmp, "cpa")
	if err := os.MkdirAll(cpaDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	mgr := &Manager{
		Stdout:   &out,
		ExecPath: filepath.Join(tmp, "cpa-pool"),
		GOOS:     "linux",
		GOARCH:   "amd64",
		Lang:     LangZH,
	}

	// Not installed (ZH)
	if err := mgr.RunCLI(context.Background(), []string{"-v"}); err != nil {
		t.Fatalf("cpa -v (missing, ZH) failed: %v", err)
	}
	if !strings.Contains(out.String(), "CPA 未安装") {
		t.Fatalf("expected ZH not installed output, got: %q", out.String())
	}

	// Not installed (EN)
	out.Reset()
	mgr.Lang = LangEN
	if err := mgr.RunCLI(context.Background(), []string{"-v"}); err != nil {
		t.Fatalf("cpa -v (missing, EN) failed: %v", err)
	}
	if !strings.Contains(out.String(), "CPA not installed") {
		t.Fatalf("expected EN not installed output, got: %q", out.String())
	}

	// Installed recommended version (ZH & EN)
	if err := os.WriteFile(filepath.Join(cpaDir, "cli-proxy-api"), makeFakeCPAScript(RecommendedCPAVersion), 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	mgr.Lang = LangZH
	if err := mgr.RunCLI(context.Background(), []string{"-v"}); err != nil {
		t.Fatalf("cpa -v (installed, ZH) failed: %v", err)
	}
	if !strings.Contains(out.String(), "CPA v"+RecommendedCPAVersion+" (推荐版本)") {
		t.Fatalf("unexpected ZH installed version output: %q", out.String())
	}

	out.Reset()
	mgr.Lang = LangEN
	if err := mgr.RunCLI(context.Background(), []string{"-v"}); err != nil {
		t.Fatalf("cpa -v (installed, EN) failed: %v", err)
	}
	if !strings.Contains(out.String(), "CPA v"+RecommendedCPAVersion+" (recommended)") {
		t.Fatalf("unexpected EN installed version output: %q", out.String())
	}
}

func TestSetupPreservesExistingHostPortUnlessExplicitlyProvided(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "bin")
	cpaDir := filepath.Join(exeDir, "cpa")
	if err := os.MkdirAll(cpaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Provide bundled plugin and recommended CPA binary so Setup stays offline.
	if err := os.WriteFile(filepath.Join(exeDir, PluginFileNameForOS("linux")), []byte("fake-so-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cpaDir, "cli-proxy-api"), makeFakeCPAScript(RecommendedCPAVersion), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeSvc := &fakeServiceManager{backend: "fake"}
	var stdout bytes.Buffer
	mgr := &Manager{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		Service:       fakeSvc,
		ExecPath:      filepath.Join(exeDir, "cpa-pool"),
		GOOS:          "linux",
		GOARCH:        "amd64",
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
	}

	cfgPath := filepath.Join(cpaDir, "config.yaml")

	// 1. Initial setup with custom host/port.
	if err := mgr.RunCLI(context.Background(), []string{"setup", "-h", "127.0.0.1", "-p", "9317"}); err != nil {
		t.Fatalf("initial setup failed: %v\n%s", err, stdout.String())
	}
	host, port, ok := ReadHostPortFromConfig(cfgPath)
	if !ok || host != "127.0.0.1" || port != 9317 {
		t.Fatalf("after initial setup: host=%q port=%d ok=%v, want (127.0.0.1, 9317, true)", host, port, ok)
	}

	// 2. Re-run setup with no -h/-p flags -> must preserve existing 127.0.0.1:9317.
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"setup"}); err != nil {
		t.Fatalf("rerun setup without flags failed: %v\n%s", err, stdout.String())
	}
	host, port, ok = ReadHostPortFromConfig(cfgPath)
	if !ok || host != "127.0.0.1" || port != 9317 {
		t.Fatalf("after rerun without flags: host=%q port=%d ok=%v, want (127.0.0.1, 9317, true)", host, port, ok)
	}
	if st, ok := mgr.loadManagedState(); !ok || st.Host != "127.0.0.1" || st.Port != 9317 {
		t.Fatalf("managed state not preserved: %+v (ok=%v)", st, ok)
	}

	// 3. Re-run setup with explicit -h only -> overrides host, preserves port 9317.
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"setup", "-h", "0.0.0.0"}); err != nil {
		t.Fatalf("rerun setup with -h failed: %v\n%s", err, stdout.String())
	}
	host, port, ok = ReadHostPortFromConfig(cfgPath)
	if !ok || host != "0.0.0.0" || port != 9317 {
		t.Fatalf("after rerun with -h 0.0.0.0: host=%q port=%d ok=%v, want (0.0.0.0, 9317, true)", host, port, ok)
	}

	// 4. Re-run setup with explicit -p only -> preserves host 0.0.0.0, overrides port to 8317.
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"setup", "-p", "8317"}); err != nil {
		t.Fatalf("rerun setup with -p failed: %v\n%s", err, stdout.String())
	}
	host, port, ok = ReadHostPortFromConfig(cfgPath)
	if !ok || host != "0.0.0.0" || port != 8317 {
		t.Fatalf("after rerun with -p 8317: host=%q port=%d ok=%v, want (0.0.0.0, 8317, true)", host, port, ok)
	}

	// 5. Explicit invalid port -p 0 must return an error.
	stdout.Reset()
	if err := mgr.RunCLI(context.Background(), []string{"setup", "-p", "0"}); err == nil {
		t.Fatalf("expected error for explicit -p 0, got nil")
	}
}

func TestPoolUpdateRunsNewBinaryMigrateAndRollsBackOnFailure(t *testing.T) {
	t.Setenv("CPA_POOL_REPO", "test-owner/cpa-pool")
	t.Setenv("CPA_POOL_DOWNLOAD_URL", "")

	tmp := t.TempDir()
	exePath := filepath.Join(tmp, "cpa-pool")
	dataDir := filepath.Join(tmp, "custom-data")
	if err := os.WriteFile(exePath, []byte("cpa-pool-binary-0.1.1"), 0o755); err != nil {
		t.Fatal(err)
	}

	pluginPath := filepath.Join(tmp, "cpa-pool-router.so")
	if err := os.WriteFile(pluginPath, []byte("router-0.1.1"), 0o644); err != nil {
		t.Fatal(err)
	}
	tar020 := makeTarGzFiles(t, [2]string{"cpa-pool", "cpa-pool-binary-0.2.0"}, [2]string{"cpa-pool-router.so", "router-0.2.0"})
	tar030 := makeTarGzFiles(t, [2]string{"cpa-pool", "cpa-pool-binary-0.3.0"}, [2]string{"cpa-pool-router.so", "router-0.3.0"})

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test-owner/cpa-pool/releases/tags/v0.2.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubAsset{{
					Name:               "cpa-pool_v0.2.0_linux_amd64.tar.gz",
					BrowserDownloadURL: server.URL + "/dl/cpa-pool-0.2.0.tar.gz",
				}},
			})
		case "/repos/test-owner/cpa-pool/releases/tags/v0.3.0":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.3.0",
				Assets: []githubAsset{{
					Name:               "cpa-pool_v0.3.0_linux_amd64.tar.gz",
					BrowserDownloadURL: server.URL + "/dl/cpa-pool-0.3.0.tar.gz",
				}},
			})
		case "/dl/cpa-pool-0.2.0.tar.gz":
			_, _ = w.Write(tar020)
		case "/dl/cpa-pool-0.3.0.tar.gz":
			_, _ = w.Write(tar030)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	fakeSvc := &fakeServiceManager{backend: "fake", installed: true, running: true}
	var stdout bytes.Buffer
	migrateCalls := 0
	var seenBinary, seenDataDir string
	var migrateErr error

	mgr := &Manager{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		HTTPClient:    server.Client(),
		Service:       fakeSvc,
		ExecPath:      exePath,
		GOOS:          "linux",
		GOARCH:        "amd64",
		GitHubAPIBase: server.URL,
		GitHubBase:    server.URL,
		SkipAppDBSync: true,
		SkipHTTPWait:  true,
		MigratePoolBinary: func(_ context.Context, gotExe, gotDataDir string) (string, error) {
			migrateCalls++
			b, _ := os.ReadFile(gotExe)
			seenBinary = string(b)
			seenDataDir = gotDataDir
			if fakeSvc.running {
				t.Errorf("service must stay stopped while running new binary migrate")
			}
			if migrateErr != nil {
				return "", migrateErr
			}
			return "schema v202611290003", nil
		},
	}
	if err := mgr.savePoolState(PoolServiceState{Addr: "127.0.0.1:18399", DataDir: dataDir}); err != nil {
		t.Fatal(err)
	}

	// 1. Successful update: replaces binary, runs new binary migrate against service dataDir, then restarts service.
	if err := mgr.RunPoolUpdateCLI(context.Background(), []string{"-v", "0.2.0"}); err != nil {
		t.Fatalf("update -v 0.2.0 failed: %v\n%s", err, stdout.String())
	}
	if migrateCalls != 1 || seenBinary != "cpa-pool-binary-0.2.0" || seenDataDir != dataDir {
		t.Fatalf("migrate calls=%d seenBinary=%q seenDataDir=%q want (%q, %q)", migrateCalls, seenBinary, seenDataDir, "cpa-pool-binary-0.2.0", dataDir)
	}
	if !fakeSvc.running {
		t.Fatal("expected service restarted after successful update and migration")
	}
	if got, _ := os.ReadFile(pluginPath); string(got) != "router-0.2.0" {
		t.Fatalf("bundled router plugin = %q, want router-0.2.0", got)
	}
	if !strings.Contains(stdout.String(), "cpa-pool cpa install plugin") {
		t.Fatalf("expected a hint to reinstall the router plugin, output:\n%s", stdout.String())
	}

	// 2. Failed migration: must roll back binary to 0.2.0 and restart previous service.
	migrateErr = errors.New("boom: bad migration")
	stdout.Reset()
	if err := mgr.RunPoolUpdateCLI(context.Background(), []string{"-v", "0.3.0"}); err == nil {
		t.Fatalf("expected error when new binary migration fails, output:\n%s", stdout.String())
	}
	gotBin, err := os.ReadFile(exePath)
	if err != nil || string(gotBin) != "cpa-pool-binary-0.2.0" {
		t.Fatalf("binary after migration failure = %q (err=%v), want rolled back to 0.2.0", string(gotBin), err)
	}
	if !fakeSvc.running {
		t.Fatal("expected old service restarted after migration rollback")
	}
	if got, _ := os.ReadFile(pluginPath); string(got) != "router-0.2.0" {
		t.Fatalf("router plugin after migration failure = %q, want rolled back to router-0.2.0", got)
	}
}

func TestRunBinaryMigrateHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script helper test")
	}
	tmp := t.TempDir()
	script := filepath.Join(tmp, "cpa-pool")
	body := "#!/bin/sh\nif [ \"$1\" != \"migrate\" ]; then echo wrong-arg >&2; exit 2; fi\necho \"migration completed: db=$CPA_POOL_DATA_DIR/db/cpa_pool.sqlite3 previous_version=202611290002 current_version=202611290003 target_version=202611290003\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	summary, err := runBinaryMigrate(context.Background(), script, filepath.Join(tmp, "data"))
	if err != nil || summary != "schema v202611290003" {
		t.Fatalf("runBinaryMigrate ok case: summary=%q err=%v", summary, err)
	}

	failScript := filepath.Join(tmp, "cpa-pool-fail")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'migration sql failed' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runBinaryMigrate(context.Background(), failScript, filepath.Join(tmp, "data")); err == nil || !strings.Contains(err.Error(), "migration sql failed") {
		t.Fatalf("expected migration error with stderr output, got %v", err)
	}
}
