package cpamanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	backendApp "cpa-pool/backend/internal/app"
)

const (
	PoolServiceName      = "cpa-pool"
	PoolLaunchdLabel     = "com.cpapool.server"
	poolServiceStateFile = ".cpa-pool-service.json"
)

// CurrentPoolVersion and DefaultPoolRepo can be overridden at build time via -ldflags -X.
var (
	CurrentPoolVersion = "0.1.6"
	DefaultPoolRepo    = "guleoo/cpa-pool"
)

type PoolServiceState struct {
	Addr           string `json:"addr"`
	DataDir        string `json:"data_dir"`
	ServiceName    string `json:"service_name"`
	ServiceBackend string `json:"service_backend,omitempty"`
	UpdatedAt      string `json:"updated_at"`
}

type PoolInstallOptions struct {
	Addr    string
	DataDir string
}

func PoolBinaryNameForOS(goos string) string {
	if goos == "windows" {
		return "cpa-pool.exe"
	}
	return "cpa-pool"
}

func (m *Manager) poolRepo() string {
	if env := strings.TrimSpace(os.Getenv("CPA_POOL_REPO")); env != "" {
		return env
	}
	return DefaultPoolRepo
}

func (m *Manager) poolStateFilePath() string {
	return filepath.Join(m.executableDir(), poolServiceStateFile)
}

func (m *Manager) loadPoolState() (PoolServiceState, bool) {
	raw, err := os.ReadFile(m.poolStateFilePath())
	if err != nil {
		return PoolServiceState{}, false
	}
	var st PoolServiceState
	if err := json.Unmarshal(raw, &st); err != nil {
		return PoolServiceState{}, false
	}
	return st, true
}

// inheritPoolServiceEnv points CLI commands at the installed cpa-pool service.
// The service unit sets CPA_POOL_ADDR and CPA_POOL_DATA_DIR, but a shell running
// `cpa-pool cpa ...` usually does not: without this, the CLI would fall back to
// the default address (writing a wrong router rules_url into CPA's config) and to
// ./data relative to the working directory. Variables already set are kept.
func (m *Manager) inheritPoolServiceEnv() {
	st, ok := m.loadPoolState()
	if !ok {
		return
	}
	if addr := strings.TrimSpace(st.Addr); addr != "" &&
		envUnset("CPA_POOL_ADDR", "CPA_HELPER_NEXT_ADDR", "CPA_HELPER_ADDR") {
		_ = os.Setenv("CPA_POOL_ADDR", addr)
	}
	if dir := strings.TrimSpace(st.DataDir); dir != "" &&
		envUnset("CPA_POOL_DATA_DIR", "CPA_HELPER_NEXT_DATA_DIR", "CPA_HELPER_DATA_DIR") {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(m.executableDir(), dir)
		}
		_ = os.Setenv("CPA_POOL_DATA_DIR", dir)
	}
}

func envUnset(names ...string) bool {
	for _, name := range names {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return false
		}
	}
	return true
}

func (m *Manager) savePoolState(st PoolServiceState) error {
	st.ServiceName = PoolServiceName
	st.UpdatedAt = time.Now().Format(time.RFC3339)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.poolStateFilePath(), raw, 0o600)
}

func (m *Manager) resolvePoolAddrAndDataDir(explicitAddr, explicitDataDir string) (addr string, dataDir string, err error) {
	st, hasState := m.loadPoolState()

	addr = strings.TrimSpace(explicitAddr)
	if addr == "" {
		addr = strings.TrimSpace(os.Getenv("CPA_POOL_ADDR"))
	}
	if addr == "" && hasState {
		addr = strings.TrimSpace(st.Addr)
	}
	if addr == "" {
		addr = ":18317"
	}
	_, portText, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return "", "", errors.New(m.tf("监听地址 %q 格式无效（请使用 host:port 或 :port，例如 :18317）", "invalid listen address %q (use host:port or :port, e.g. :18317)", addr))
	}
	port, pErr := strconv.Atoi(portText)
	if pErr != nil || port < 1 || port > 65535 {
		return "", "", errors.New(m.tf("监听地址 %q 端口无效（范围 1-65535）", "invalid port in listen address %q (range 1-65535)", addr))
	}

	dataDir = strings.TrimSpace(explicitDataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(os.Getenv("CPA_POOL_DATA_DIR"))
	}
	if dataDir == "" && hasState && strings.TrimSpace(st.DataDir) != "" {
		dataDir = strings.TrimSpace(st.DataDir)
	}
	if dataDir == "" {
		if paths, pErr := backendApp.ResolveRuntimePaths(); pErr == nil && paths.DataDir != "" {
			dataDir = paths.DataDir
		} else {
			dataDir = filepath.Join(m.executableDir(), "data")
		}
	}
	absDataDir, absErr := filepath.Abs(dataDir)
	if absErr != nil {
		return "", "", absErr
	}
	return addr, absDataDir, nil
}

func (m *Manager) poolServiceSpec(addr, dataDir string) ServiceSpec {
	exe := m.executablePath()
	workDir := m.executableDir()
	logDir := filepath.Join(dataDir, "logs")
	env := map[string]string{
		"CPA_POOL_ADDR":     addr,
		"CPA_POOL_DATA_DIR": dataDir,
	}
	if front := strings.TrimSpace(os.Getenv("CPA_POOL_FRONTEND_DIST")); front != "" {
		env["CPA_POOL_FRONTEND_DIST"] = front
	}
	return ServiceSpec{
		Name:        PoolServiceName,
		Label:       PoolLaunchdLabel,
		DisplayName: "CPA-Pool Control Plane",
		Description: "CPA-Pool AI resource pool & plan-mode control plane",
		WorkDir:     workDir,
		ExecPath:    exe,
		ExecArgs:    []string{"serve"},
		Env:         env,
		LogDir:      logDir,
		PIDFile:     filepath.Join(dataDir, "cpa-pool.pid"),
		LogFile:     filepath.Join(logDir, "cpa-pool.log"),
		WrapperExe:  exe,
		WrapperArgs: []string{"_winservice"},
	}
}

func (m *Manager) poolServiceManager(addr, dataDir string) (ServiceManager, error) {
	if m.Service != nil {
		return m.Service, nil
	}
	return newPlatformServiceManager(m.poolServiceSpec(addr, dataDir))
}

// InstallPoolService performs preflight checks and registers the `cpa-pool` OS service.
func (m *Manager) InstallPoolService(ctx context.Context, opts PoolInstallOptions) error {
	m.stepStart(1, 4, m.t("检查程序与运行配置", "Checking binary and runtime config"))
	addr, dataDir, err := m.resolvePoolAddrAndDataDir(opts.Addr, opts.DataDir)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("创建数据目录 %s 失败: %w", "failed to create data directory %s: %w"), dataDir, err)
	}
	m.stepOK(fmt.Sprintf("v%s, %s/%s, %s", NormalizeVersion(CurrentPoolVersion), m.targetOS(), m.targetArch(), addr))

	m.stepStart(2, 4, m.t("检查数据库迁移", "Checking database migrations"))
	if !m.SkipAppDBSync {
		schemaVer, migErr := runQuietMigrate(ctx, dataDir)
		if migErr != nil {
			m.stepFail(migErr.Error())
			return fmt.Errorf(m.t("数据库迁移检查失败: %w", "database migration check failed: %w"), migErr)
		}
		m.stepOK(fmt.Sprintf("schema v%d", schemaVer))
	} else {
		m.stepSkip(m.t("测试模式", "test mode"))
	}

	m.stepStart(3, 4, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	if st, stErr := svc.Status(ctx); stErr == nil && st.Installed {
		m.stepOK(m.tf("%s, 已安装（将更新）", "%s, installed (updating)", svc.Backend()))
	} else {
		m.stepOK(m.tf("%s, 首次安装", "%s, fresh install", svc.Backend()))
	}

	m.stepStart(4, 4, m.tf("注册 %s 系统服务", "Registering %s OS service", PoolServiceName))
	if err := svc.Install(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("安装 %s 服务失败: %w", "failed to install %s service: %w"), PoolServiceName, err)
	}
	_ = m.savePoolState(PoolServiceState{
		Addr:           addr,
		DataDir:        dataDir,
		ServiceBackend: svc.Backend(),
	})
	m.stepOK(svc.Backend())
	return nil
}

// UninstallPoolService performs preflight checks, stops if running, and removes the `cpa-pool` OS service.
func (m *Manager) UninstallPoolService(ctx context.Context) error {
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		return err
	}

	m.stepStart(1, 3, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	st, stErr := svc.Status(ctx)
	if stErr != nil {
		m.stepFail(stErr.Error())
		return fmt.Errorf(m.t("查询 %s 服务状态失败: %w", "failed to query %s status: %w"), PoolServiceName, stErr)
	}
	if !st.Installed && !st.Running {
		m.stepSkip(m.t("未安装，无需卸载", "not installed"))
		_ = os.Remove(m.poolStateFilePath())
		return nil
	}
	m.stepOK(fmt.Sprintf("%s, running=%v", svc.Backend(), st.Running))

	m.stepStart(2, 3, m.tf("停止 %s 服务", "Stopping %s service", PoolServiceName))
	if st.Running {
		if err := svc.Stop(ctx); err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("卸载前停止 %s 失败: %w", "failed to stop %s before uninstall: %w"), PoolServiceName, err)
		}
		m.stepOK(m.tf("已停止，%s 不受影响", "stopped, %s unaffected", ServiceName))
	} else {
		m.stepSkip(m.t("已处于停止状态", "already stopped"))
	}

	m.stepStart(3, 3, m.tf("卸载 %s 系统服务", "Uninstalling %s OS service", PoolServiceName))
	if err := svc.Uninstall(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("卸载 %s 服务失败: %w", "failed to uninstall %s service: %w"), PoolServiceName, err)
	}
	_ = os.Remove(m.poolStateFilePath())
	m.stepOK(m.tf("已卸载，数据目录已保留: %s", "uninstalled, data kept at: %s", dataDir))
	return nil
}

// StartPoolService runs preflight checks and starts the `cpa-pool` OS service.
func (m *Manager) StartPoolService(ctx context.Context) error {
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		return err
	}

	m.stepStart(1, 3, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	st, stErr := svc.Status(ctx)
	if stErr != nil {
		m.stepFail(stErr.Error())
		return fmt.Errorf(m.t("查询 %s 状态失败: %w", "failed to query %s status: %w"), PoolServiceName, stErr)
	}
	if st.Running {
		m.stepSkip(m.tf("已在运行中 (PID %d)", "already running (PID %d)", st.PID))
		return nil
	}
	if !st.Installed {
		m.stepFail(m.t("服务未安装", "service not installed"))
		return errors.New(m.tf(
			"未检测到已安装的 %s 系统服务，请先执行 `cpa-pool install service`（前台运行请用 `cpa-pool serve`）",
			"%s service is not installed; run `cpa-pool install service` first (or `cpa-pool serve` for foreground)",
			PoolServiceName,
		))
	}
	m.stepOK(svc.Backend())

	m.stepStart(2, 3, m.t("检查数据库与监听端口", "Checking database and listen port"))
	if !m.SkipAppDBSync {
		schemaVer, migErr := runQuietMigrate(ctx, dataDir)
		if migErr != nil {
			m.stepFail(migErr.Error())
			return fmt.Errorf(m.t("启动前数据库检查失败: %w", "database check failed before start: %w"), migErr)
		}
		if isTCPPortOpen(addr) {
			m.stepOK(m.tf("schema v%d, 警告: %s 端口已被占用", "schema v%d, warning: %s port in use", schemaVer, addr))
		} else {
			m.stepOK(m.tf("schema v%d, %s 可用", "schema v%d, %s available", schemaVer, addr))
		}
	} else {
		m.stepOK(addr)
	}

	m.stepStart(3, 3, m.tf("启动 %s 服务", "Starting %s service", PoolServiceName))
	if err := svc.Start(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("启动 %s 服务失败: %w", "failed to start %s service: %w"), PoolServiceName, err)
	}
	if m.waitPoolReady(ctx, addr, 6*time.Second) {
		m.stepOK(m.tf("HTTP 就绪 http://%s", "HTTP ready http://%s", probeAddrHostPort(addr)))
	} else {
		m.stepOK(m.t("已启动", "started"))
	}
	return nil
}

// StopPoolService runs preflight checks and stops the `cpa-pool` OS service without stopping CPA.
func (m *Manager) StopPoolService(ctx context.Context) error {
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		return err
	}

	m.stepStart(1, 2, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	st, stErr := svc.Status(ctx)
	if stErr != nil {
		m.stepFail(stErr.Error())
		return fmt.Errorf(m.t("查询 %s 状态失败: %w", "failed to query %s status: %w"), PoolServiceName, stErr)
	}
	if !st.Installed && !st.Running {
		m.stepSkip(m.t("未安装且未运行", "not installed and not running"))
		return nil
	}
	if !st.Running {
		m.stepSkip(m.t("已处于停止状态", "already stopped"))
		return nil
	}
	m.stepOK(m.tf("运行中 (PID %d)", "running (PID %d)", st.PID))

	m.stepStart(2, 2, m.tf("停止 %s 服务", "Stopping %s service", PoolServiceName))
	if err := svc.Stop(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("停止 %s 服务失败: %w", "failed to stop %s service: %w"), PoolServiceName, err)
	}
	m.stepOK(m.tf("已停止，%s 独立运行不受影响", "stopped, %s remains unaffected", ServiceName))
	return nil
}

// RestartPoolService runs preflight checks and restarts the `cpa-pool` OS service.
func (m *Manager) RestartPoolService(ctx context.Context) error {
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		return err
	}

	m.stepStart(1, 3, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	st, stErr := svc.Status(ctx)
	if stErr != nil {
		m.stepFail(stErr.Error())
		return fmt.Errorf(m.t("查询 %s 状态失败: %w", "failed to query %s status: %w"), PoolServiceName, stErr)
	}
	if !st.Installed {
		m.stepFail(m.t("服务未安装", "service not installed"))
		return errors.New(m.tf(
			"未检测到已安装的 %s 系统服务，请先执行 `cpa-pool install service`",
			"%s service is not installed; run `cpa-pool install service` first",
			PoolServiceName,
		))
	}
	m.stepOK(fmt.Sprintf("%s, running=%v", svc.Backend(), st.Running))

	m.stepStart(2, 3, m.t("检查数据库状态", "Checking database status"))
	if !m.SkipAppDBSync {
		schemaVer, migErr := runQuietMigrate(ctx, dataDir)
		if migErr != nil {
			m.stepFail(migErr.Error())
			return fmt.Errorf(m.t("重启前数据库检查失败: %w", "database check failed before restart: %w"), migErr)
		}
		m.stepOK(fmt.Sprintf("schema v%d", schemaVer))
	} else {
		m.stepSkip(m.t("测试模式", "test mode"))
	}

	m.stepStart(3, 3, m.tf("重启 %s 服务", "Restarting %s service", PoolServiceName))
	if err := svc.Restart(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("重启 %s 服务失败: %w", "failed to restart %s service: %w"), PoolServiceName, err)
	}
	if m.waitPoolReady(ctx, addr, 6*time.Second) {
		m.stepOK(m.tf("HTTP 就绪 http://%s", "HTTP ready http://%s", probeAddrHostPort(addr)))
	} else {
		m.stepOK(m.t("已重启", "restarted"))
	}
	return nil
}

// PrintPoolVersion prints the cpa-pool binary version and target platform.
func (m *Manager) PrintPoolVersion() {
	fmt.Fprintf(m.out(), "cpa-pool v%s (%s/%s)\n", NormalizeVersion(CurrentPoolVersion), m.targetOS(), m.targetArch())
}

// PrintPoolStatus prints the status of the cpa-pool service.
func (m *Manager) PrintPoolStatus(ctx context.Context) error {
	w := m.out()
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	svc, err := m.poolServiceManager(addr, dataDir)
	if err != nil {
		return err
	}
	st, stErr := svc.Status(ctx)
	stateText := m.t("未安装", "not installed")
	if stErr != nil {
		stateText = m.t("查询异常: ", "status error: ") + stErr.Error()
	} else if st.Running {
		stateText = m.t("运行中", "running")
		if st.PID > 0 {
			stateText += fmt.Sprintf(" (PID %d)", st.PID)
		}
	} else if st.Installed {
		stateText = m.t("已停止", "stopped")
	}
	httpOK := m.probePoolReady(ctx, addr)
	httpText := m.t("不可达", "unreachable")
	if httpOK {
		httpText = m.t("正常", "healthy")
	}
	fmt.Fprintf(w, m.t("程序路径:       %s (v%s)\n", "Binary:         %s (v%s)\n"), m.executablePath(), NormalizeVersion(CurrentPoolVersion))
	fmt.Fprintf(w, m.t("数据目录:       %s\n", "Data Dir:       %s\n"), dataDir)
	fmt.Fprintf(w, m.t("监听地址:       %s (HTTP: %s)\n", "Listen Addr:    %s (HTTP: %s)\n"), addr, httpText)
	fmt.Fprintf(w, m.t("系统服务:       %s [%s] (%s)\n", "OS Service:     %s [%s] (%s)\n"), PoolServiceName, stateText, svc.Backend())
	if st.Detail != "" {
		fmt.Fprintf(w, m.t("服务详情:       %s\n", "Service Detail: %s\n"), st.Detail)
	}
	return nil
}

// UpdatePool updates the `cpa-pool` binary itself to a specific version or latest release (`lts`),
// runs the new binary's database migrations, and restarts the OS service if it was running.
func (m *Manager) UpdatePool(ctx context.Context, opts UpdateOptions) error {
	goos := m.targetOS()
	goarch := m.targetArch()
	exePath := m.executablePath()
	curVer := NormalizeVersion(CurrentPoolVersion)

	m.stepStart(1, 5, m.t("解析目标 cpa-pool 版本", "Resolving target cpa-pool version"))
	var targetVer string
	var preloaded *githubRelease
	switch strings.ToLower(strings.TrimSpace(opts.Mode)) {
	case "lts":
		url := fmt.Sprintf("%s/repos/%s/releases/latest", m.githubAPIBase(), m.poolRepo())
		rel, err := m.fetchGitHubRelease(ctx, url)
		if err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("查询 cpa-pool 最新版本失败: %w（可通过 CPA_POOL_REPO 或 CPA_POOL_DOWNLOAD_URL 指定源）", "failed to query latest cpa-pool release: %w (override via CPA_POOL_REPO or CPA_POOL_DOWNLOAD_URL)"), err)
		}
		targetVer = NormalizeVersion(rel.TagName)
		if targetVer == "" {
			m.stepFail(m.t("release 缺少 tag_name", "release missing tag_name"))
			return errors.New(m.t("最新 release 缺少 tag_name", "latest release is missing tag_name"))
		}
		preloaded = rel
		m.stepOK(m.tf("最新版本 v%s", "latest v%s", targetVer))
	case "version":
		targetVer = NormalizeVersion(opts.Version)
		if targetVer == "" {
			m.stepFail(m.t("版本号为空", "empty version"))
			return errors.New(m.t("请通过 -v 指定版本号，例如: cpa-pool update -v 0.2.0", "please specify a version with -v, e.g. cpa-pool update -v 0.2.0"))
		}
		m.stepOK(m.tf("指定版本 v%s", "requested v%s", targetVer))
	default:
		m.stepFail(m.t("无效模式", "invalid mode"))
		return errors.New(m.tf("不支持的更新目标 %q（请使用 -v <x.x.x> 或 lts）", "unsupported update target %q (use -v <x.x.x> or lts)", opts.Mode))
	}

	m.stepStart(2, 5, m.t("检查当前版本与目录权限", "Checking current version and write permission"))
	if !opts.Force && curVer != "" && curVer == targetVer {
		m.stepSkip(m.tf("已是 v%s，无需更新", "already on v%s", targetVer))
		return nil
	}
	if err := checkDirWritable(filepath.Dir(exePath)); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("可执行文件所在目录不可写 (%s): %w", "executable directory is not writable (%s): %w"), filepath.Dir(exePath), err)
	}
	m.stepOK(fmt.Sprintf("v%s -> v%s, %s/%s", curVer, targetVer, goos, goarch))

	m.stepStart(3, 5, m.tf("检查 %s 服务状态", "Checking %s service status", PoolServiceName))
	addr, dataDir, _ := m.resolvePoolAddrAndDataDir("", opts.Dir)
	svc, svcErr := m.poolServiceManager(addr, dataDir)
	wasRunning := false
	if svcErr == nil {
		if st, stErr := svc.Status(ctx); stErr == nil && st.Running {
			wasRunning = true
		}
	}
	if wasRunning {
		if err := svc.Stop(ctx); err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("更新前停止 %s 服务失败: %w", "failed to stop %s service before update: %w"), PoolServiceName, err)
		}
		m.stepOK(m.t("已暂停运行中的服务", "stopped running service"))
	} else {
		m.stepOK(m.t("服务未运行", "service not running"))
	}

	m.stepStart(4, 5, m.tf("下载并替换 cpa-pool v%s", "Downloading and replacing cpa-pool v%s", targetVer))
	downloadURLs := m.resolvePoolDownloadURLs(ctx, targetVer, goos, goarch, preloaded)
	tmpDir, err := os.MkdirTemp(filepath.Dir(exePath), ".cpa-pool-update-*")
	if err != nil {
		m.stepFail(err.Error())
		if wasRunning {
			_ = svc.Start(ctx)
		}
		return err
	}
	defer os.RemoveAll(tmpDir)

	var extractedPath string
	var lastErr error
	// The release archive also bundles the router plugin; keep it next to the
	// binary in step so `cpa-pool cpa install plugin` installs the matching build.
	pluginName := PluginFileNameForOS(goos)
	newPluginPath := ""
	for _, dlURL := range downloadURLs {
		archivePath, archiveType, dlErr := m.downloadToTemp(ctx, dlURL, tmpDir)
		if dlErr != nil {
			lastErr = dlErr
			continue
		}
		binPath, extErr := extractPoolBinary(archivePath, archiveType, goos, tmpDir)
		if extErr != nil {
			lastErr = extErr
			continue
		}
		extractedPath = binPath
		if archiveType != "raw" {
			candidate := filepath.Join(tmpDir, pluginName+".new")
			if err := extractArchiveEntry(archivePath, archiveType, pluginName, candidate, 0o644); err == nil {
				newPluginPath = candidate
			}
		}
		break
	}
	if extractedPath == "" {
		if lastErr == nil {
			lastErr = errors.New(m.t("未找到可下载的发布包", "no downloadable release archive found"))
		}
		m.stepFail(lastErr.Error())
		if wasRunning {
			_ = svc.Start(ctx)
		}
		return fmt.Errorf(m.t("下载并解压 cpa-pool v%s 失败: %w", "failed to download/extract cpa-pool v%s: %w"), targetVer, lastErr)
	}
	if goos != "windows" {
		if err := os.Chmod(extractedPath, 0o755); err != nil {
			m.stepFail(err.Error())
			if wasRunning {
				_ = svc.Start(ctx)
			}
			return err
		}
	}

	// Keep a copy of the previous binary inside tmpDir so we can roll back cleanly
	// if running the new binary's database migrations fails.
	backupPath := filepath.Join(tmpDir, PoolBinaryNameForOS(goos)+".prev")
	hadBackup := false
	if _, statErr := os.Stat(exePath); statErr == nil {
		if cpErr := copyFile(exePath, backupPath, 0o755); cpErr == nil {
			hadBackup = true
		}
	}

	if err := atomicReplaceFile(extractedPath, exePath); err != nil {
		m.stepFail(err.Error())
		if wasRunning {
			_ = svc.Start(ctx)
		}
		return fmt.Errorf(m.t("替换 cpa-pool 可执行文件失败: %w", "failed to replace cpa-pool binary: %w"), err)
	}

	pluginPath := filepath.Join(filepath.Dir(exePath), pluginName)
	pluginBackupPath := filepath.Join(tmpDir, pluginName+".prev")
	hadPluginBackup := false
	pluginChanged := false
	if newPluginPath != "" && !filesEqual(newPluginPath, pluginPath) {
		if _, statErr := os.Stat(pluginPath); statErr == nil {
			hadPluginBackup = copyFile(pluginPath, pluginBackupPath, 0o644) == nil
		}
		if err := atomicReplaceFile(newPluginPath, pluginPath); err != nil {
			fmt.Fprintln(m.out(), m.tf("警告: 更新路由插件 %s 失败: %v", "Warning: failed to update router plugin %s: %v", pluginPath, err))
		} else {
			pluginChanged = true
		}
	}
	restorePlugin := func() {
		if !pluginChanged {
			return
		}
		if hadPluginBackup {
			_ = atomicReplaceFile(pluginBackupPath, pluginPath)
		} else {
			_ = os.Remove(pluginPath)
		}
	}
	m.stepOK(m.tf("已替换至 v%s", "replaced with v%s", targetVer))

	m.stepStart(5, 5, m.t("迁移数据库表结构并恢复服务", "Migrating database schema and resuming service"))
	migSummary := ""
	shouldMigrate := !m.SkipAppDBSync || m.MigratePoolBinary != nil
	if shouldMigrate {
		migrateFn := m.MigratePoolBinary
		if migrateFn == nil {
			migrateFn = runBinaryMigrate
		}
		summary, migErr := migrateFn(ctx, exePath, dataDir)
		if migErr != nil {
			rolledBack := false
			if hadBackup {
				if rbErr := atomicReplaceFile(backupPath, exePath); rbErr == nil {
					rolledBack = true
				}
			}
			restorePlugin()
			if wasRunning {
				_ = svc.Start(ctx)
			}
			if rolledBack {
				m.stepFail(m.tf("迁移失败，已回滚旧版本: %s", "migration failed, rolled back binary: %s", migErr.Error()))
				return fmt.Errorf(m.t("新版本数据库迁移失败（已回滚旧二进制）: %w", "new binary database migration failed (rolled back): %w"), migErr)
			}
			m.stepFail(migErr.Error())
			return fmt.Errorf(m.t("新版本数据库迁移失败: %w", "new binary database migration failed: %w"), migErr)
		}
		migSummary = summary
	}

	if wasRunning {
		if err := svc.Start(ctx); err != nil {
			m.stepFail(m.tf("重启服务失败: %s", "failed to restart service: %s", err.Error()))
			return fmt.Errorf(m.t("更新后重启 %s 服务失败: %w", "failed to restart %s service after update: %w"), PoolServiceName, err)
		}
		readySuffix := m.t("已重启服务", "restarted service")
		if m.waitPoolReady(ctx, addr, 6*time.Second) {
			readySuffix = m.tf("服务就绪 http://%s", "service ready http://%s", probeAddrHostPort(addr))
		}
		if migSummary != "" {
			m.stepOK(fmt.Sprintf("%s, %s", migSummary, readySuffix))
		} else {
			m.stepOK(m.tf("已更新至 v%s，%s", "updated to v%s, %s", targetVer, readySuffix))
		}
	} else if migSummary != "" {
		m.stepOK(m.tf("已更新至 v%s (%s)", "updated to v%s (%s)", targetVer, migSummary))
	} else {
		m.stepOK(m.tf("已更新至 v%s", "updated to v%s", targetVer))
	}
	if pluginChanged {
		fmt.Fprintln(m.out(), m.t(
			"提示: 路由插件已随新版本更新，请执行 `cpa-pool cpa install plugin` 并 `cpa-pool cpa restart` 让 CPA 加载新插件。",
			"Note: the router plugin changed in this version; run `cpa-pool cpa install plugin` and `cpa-pool cpa restart` so CPA loads it.",
		))
	}
	return nil
}

func (m *Manager) resolvePoolDownloadURLs(ctx context.Context, ver, goos, goarch string, rel *githubRelease) []string {
	if custom := strings.TrimSpace(os.Getenv("CPA_POOL_DOWNLOAD_URL")); custom != "" {
		return []string{custom}
	}
	if rel == nil {
		tagURL := fmt.Sprintf("%s/repos/%s/releases/tags/v%s", m.githubAPIBase(), m.poolRepo(), ver)
		if fetched, err := m.fetchGitHubRelease(ctx, tagURL); err == nil {
			rel = fetched
		}
	}
	if rel != nil && len(rel.Assets) > 0 {
		if matched := matchPoolReleaseAsset(rel.Assets, goos, goarch); matched != "" {
			return []string{matched}
		}
	}
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	// Matches `.github/workflows/build-and-release.yml`: cpa-pool_v<ver>_<goos>_<arm64|amd64>.<ext>
	// (v0.1.1 and earlier named arm64 assets "aarch64").
	var arches []string
	if strings.ToLower(goarch) == "arm64" {
		arches = []string{"arm64", "aarch64"}
	} else {
		arches = archCandidates(goarch)
	}
	urls := make([]string, 0, len(arches)*2)
	for _, arch := range arches {
		urls = append(urls, fmt.Sprintf("%s/%s/releases/download/v%s/cpa-pool_v%s_%s_%s.%s",
			m.githubBase(), m.poolRepo(), ver, ver, goos, arch, ext))
		urls = append(urls, fmt.Sprintf("%s/%s/releases/download/v%s/cpa-pool_%s_%s_%s.%s",
			m.githubBase(), m.poolRepo(), ver, ver, goos, arch, ext))
	}
	return urls
}

func matchPoolReleaseAsset(assets []githubAsset, goos, goarch string) string {
	osTokens := []string{strings.ToLower(goos)}
	if goos == "darwin" {
		osTokens = append(osTokens, "macos")
	}
	archTokens := archCandidates(goarch)
	bestScore := -1
	bestURL := ""
	for _, a := range assets {
		name := strings.ToLower(a.Name)
		if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tgz") && !strings.HasSuffix(name, ".zip") {
			continue
		}
		if strings.Contains(name, "router") || strings.Contains(name, "checksum") || strings.Contains(name, "sha256") {
			continue
		}
		osOK := false
		for _, tok := range osTokens {
			if strings.Contains(name, tok) {
				osOK = true
				break
			}
		}
		if !osOK {
			continue
		}
		archOK := false
		for _, tok := range archTokens {
			if strings.Contains(name, tok) {
				archOK = true
				break
			}
		}
		if !archOK {
			continue
		}
		score := 1
		if strings.Contains(name, "cpa-pool") {
			score += 3
		}
		if goos == "windows" && strings.HasSuffix(name, ".zip") {
			score += 2
		}
		if goos != "windows" && (strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")) {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			bestURL = a.BrowserDownloadURL
		}
	}
	return bestURL
}

func extractPoolBinary(archivePath, archiveType, goos, tmpDir string) (string, error) {
	wantName := PoolBinaryNameForOS(goos)
	outPath := filepath.Join(tmpDir, wantName)
	if archiveType == "raw" {
		if err := copyFile(archivePath, outPath, 0o755); err != nil {
			return "", err
		}
		return outPath, nil
	}
	if err := extractArchiveEntry(archivePath, archiveType, wantName, outPath, 0o755); err != nil {
		return "", err
	}
	return outPath, nil
}

// extractArchiveEntry writes the regular file whose base name is wantName
// from a tar.gz or zip archive to outPath.
func extractArchiveEntry(archivePath, archiveType, wantName, outPath string, perm os.FileMode) error {
	writeOut := func(r io.Reader) error {
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(r, maxArchiveExtractSize))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	switch archiveType {
	case "tar.gz":
		f, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("gzip open: %w", err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return fmt.Errorf("tar read: %w", err)
			}
			if hdr.Typeflag == tar.TypeReg && strings.EqualFold(filepath.Base(hdr.Name), wantName) {
				return writeOut(tr)
			}
		}
		return fmt.Errorf("未在 tar.gz 压缩包中找到 %s: %w", wantName, errArchiveEntryNotFound)
	case "zip":
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return fmt.Errorf("zip open: %w", err)
		}
		defer zr.Close()
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() || !strings.EqualFold(filepath.Base(zf.Name), wantName) {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = writeOut(rc)
			_ = rc.Close()
			return err
		}
		return fmt.Errorf("未在 zip 压缩包中找到 %s: %w", wantName, errArchiveEntryNotFound)
	default:
		return fmt.Errorf("unsupported archive type %q: %w", archiveType, errArchiveEntryNotFound)
	}
}

var errArchiveEntryNotFound = errors.New("archive entry not found")

// filesEqual reports whether two files exist and have identical content.
func filesEqual(a, b string) bool {
	da, errA := os.ReadFile(a)
	db, errB := os.ReadFile(b)
	return errA == nil && errB == nil && bytes.Equal(da, db)
}

func runBinaryMigrate(ctx context.Context, exePath, dataDir string) (string, error) {
	cmd := exec.CommandContext(ctx, exePath, "migrate")
	cmd.Dir = filepath.Dir(exePath)
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CPA_POOL_DATA_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	if strings.TrimSpace(dataDir) != "" {
		env = append(env, "CPA_POOL_DATA_DIR="+dataDir)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		if trimmed != "" {
			return "", fmt.Errorf("%w: %s", err, trimmed)
		}
		return "", err
	}
	for _, tok := range strings.Fields(trimmed) {
		if ver, ok := strings.CutPrefix(tok, "current_version="); ok && ver != "" {
			return "schema v" + ver, nil
		}
	}
	return "migrated", nil
}

func runQuietMigrate(ctx context.Context, dataDir string) (int64, error) {
	prevDataDir, hadPrev := os.LookupEnv("CPA_POOL_DATA_DIR")
	_ = os.Setenv("CPA_POOL_DATA_DIR", dataDir)
	defer func() {
		if hadPrev {
			_ = os.Setenv("CPA_POOL_DATA_DIR", prevDataDir)
		} else {
			_ = os.Unsetenv("CPA_POOL_DATA_DIR")
		}
	}()
	origLogOut := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(origLogOut)
	report, err := backendApp.Migrate(ctx)
	return report.CurrentVersion, err
}

func checkDirWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".cpa-pool-write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func probeAddrHostPort(addr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" {
		return "127.0.0.1:18317"
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func isTCPPortOpen(addr string) bool {
	conn, err := net.DialTimeout("tcp", probeAddrHostPort(addr), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (m *Manager) probePoolReady(ctx context.Context, addr string) bool {
	url := "http://" + probeAddrHostPort(addr) + "/api/ready"
	pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 1500 * time.Millisecond}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (m *Manager) waitPoolReady(ctx context.Context, addr string, timeout time.Duration) bool {
	if m.SkipHTTPWait {
		return false
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if m.probePoolReady(ctx, addr) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
	}
	return false
}

// RunPoolWindowsService is the internal Windows SCM entrypoint for `cpa-pool _winservice`.
func (m *Manager) RunPoolWindowsService(_ context.Context) error {
	if runtime.GOOS != "windows" {
		return errors.New("_winservice is only supported on Windows")
	}
	addr, dataDir, err := m.resolvePoolAddrAndDataDir("", "")
	if err != nil {
		return err
	}
	return RunWindowsServiceForSpec(m.poolServiceSpec(addr, dataDir))
}

// RunPoolInstallCLI parses `cpa-pool install service [-addr ...] [-data-dir ...]`.
func (m *Manager) RunPoolInstallCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool install service [-addr <地址>] [-data-dir <目录>]
`, `Usage:
  cpa-pool install service [-addr <addr>] [-data-dir <dir>]
`))
		return nil
	}
	if strings.TrimSpace(args[0]) != "service" {
		return errors.New(m.tf("未知的安装目标 %q（仅支持: service）", "unknown install target %q (supported: service)", args[0]))
	}
	fs := flag.NewFlagSet("install service", flag.ContinueOnError)
	fs.SetOutput(m.out())
	var opts PoolInstallOptions
	fs.StringVar(&opts.Addr, "addr", "", "HTTP listen address (default: CPA_POOL_ADDR or :18317)")
	fs.StringVar(&opts.DataDir, "data-dir", "", "Data directory (default: CPA_POOL_DATA_DIR or ./data)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	return m.InstallPoolService(ctx, opts)
}

// RunPoolUninstallCLI parses `cpa-pool uninstall service`.
func (m *Manager) RunPoolUninstallCLI(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool uninstall service
`, `Usage:
  cpa-pool uninstall service
`))
		return nil
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) != "service" {
		return errors.New(m.t("请指定卸载目标：cpa-pool uninstall service", "please specify uninstall target: cpa-pool uninstall service"))
	}
	return m.UninstallPoolService(ctx)
}

// RunPoolUpdateCLI parses `cpa-pool update -v <x.x.x>` or `cpa-pool update lts`.
func (m *Manager) RunPoolUpdateCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || hasLongHelp(args) || args[0] == "help" || args[0] == "-h" {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool update -v <x.x.x> [-f] [-data-dir <目录>]   将 cpa-pool 更新至指定版本并迁移表结构
  cpa-pool update lts [-f] [-data-dir <目录>]          将 cpa-pool 更新至最新稳定版并迁移表结构
`, `Usage:
  cpa-pool update -v <x.x.x> [-f] [-data-dir <dir>]   Update cpa-pool to a specific version and migrate DB
  cpa-pool update lts [-f] [-data-dir <dir>]          Update cpa-pool to the latest release and migrate DB
`))
		return nil
	}

	var opts UpdateOptions
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "lts":
			if opts.Mode != "" {
				return errors.New(m.tf("重复指定更新目标 %q", "duplicate update target %q", tok))
			}
			opts.Mode = "lts"
		case strings.HasPrefix(tok, "-"):
			flagArgs = append(flagArgs, tok)
			if (tok == "-v" || tok == "--version" || tok == "-data-dir" || tok == "--data-dir") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		default:
			return errors.New(m.tf("未知的更新参数 %q（请使用 -v <x.x.x> 或 lts）", "unknown update argument %q (use -v <x.x.x> or lts)", tok))
		}
	}

	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(m.out())
	fs.StringVar(&opts.Version, "v", "", "Target cpa-pool version (e.g. 0.2.0)")
	fs.StringVar(&opts.Version, "version", "", "Target cpa-pool version (e.g. 0.2.0)")
	fs.StringVar(&opts.Dir, "data-dir", "", "Data directory for database migration (default: CPA_POOL_DATA_DIR or service state)")
	fs.BoolVar(&opts.Force, "f", false, "Force reinstall even if already on target version")
	fs.BoolVar(&opts.Force, "force", false, "Force reinstall even if already on target version")
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if strings.TrimSpace(opts.Version) != "" {
		if opts.Mode != "" {
			return errors.New(m.t("不能同时指定 -v 与 lts", "cannot combine -v with lts"))
		}
		opts.Mode = "version"
	}
	if opts.Mode == "" {
		return errors.New(m.t("请指定更新目标：-v <x.x.x> 或 lts", "please specify an update target: -v <x.x.x> or lts"))
	}
	return m.UpdatePool(ctx, opts)
}
