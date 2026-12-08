package cpamanager

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	backendApp "cpa-pool/backend/internal/app"
)

const (
	RecommendedCPAVersion = "8.1.18"
	ServiceName           = "cpa-pool-cpa"
	RouterPluginName      = "cpa-pool-router"
	DefaultHost           = "0.0.0.0"
	DefaultPort           = 8317
	managedStateFileName  = ".cpa-pool-cpa.json"
)

type ManagedState struct {
	Dir            string `json:"dir"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	ServiceName    string `json:"service_name"`
	ServiceBackend string `json:"service_backend,omitempty"`
	UpdatedAt      string `json:"updated_at"`
}

type SetupOptions struct {
	Dir          string
	Host         string
	Port         int
	PortExplicit bool
	AutoConfirm  bool
	SkipStart    bool
}

type UpdateOptions struct {
	Dir     string
	Mode    string // "default", "lts", "version"
	Version string
	Force   bool
}

type StatusReport struct {
	Dir                string
	BinaryPath         string
	ConfigPath         string
	BinaryExists       bool
	InstalledVersion   string
	RecommendedVersion string
	VersionMatches     bool
	Host               string
	Port               int
	ServiceName        string
	ServiceBackend     string
	ServiceInstalled   bool
	ServiceEnabled     bool
	ServiceRunning     bool
	ServicePID         int
	ServiceDetail      string
	HTTPHealthy        bool
	LiveCPAVersion     string
	PluginPath         string
	PluginInstalled    bool
	PluginLoaded       *bool
	PluginRulesVersion int64
	PluginSyncedOnce   bool
}

type Manager struct {
	Stdin         io.Reader
	Stdout        io.Writer
	HTTPClient    *http.Client
	Service       ServiceManager
	ExecPath      string
	GOOS          string
	GOARCH        string
	Lang          string // Optional override: "zh" or "en"; defaults to system locale.
	GitHubAPIBase string
	GitHubBase    string
	CPARepo       string
	// SkipAppDBSync can be set in unit tests that do not initialize SQLite.
	SkipAppDBSync bool
	// SkipHTTPWait skips readiness polling loops in unit tests using fake services.
	SkipHTTPWait bool
	// MigratePoolBinary overrides invoking `<new-cpa-pool> migrate` during UpdatePool (used in unit tests).
	MigratePoolBinary func(ctx context.Context, exePath, dataDir string) (string, error)
}

func NewManager(stdin io.Reader, stdout io.Writer) *Manager {
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	return &Manager{
		Stdin:  stdin,
		Stdout: stdout,
	}
}

func (m *Manager) out() io.Writer {
	if m.Stdout != nil {
		return m.Stdout
	}
	return os.Stdout
}

func (m *Manager) in() io.Reader {
	if m.Stdin != nil {
		return m.Stdin
	}
	return os.Stdin
}

func (m *Manager) executablePath() string {
	if strings.TrimSpace(m.ExecPath) != "" {
		return m.ExecPath
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			return resolved
		}
		return exe
	}
	return "cpa-pool"
}

func (m *Manager) executableDir() string {
	if strings.TrimSpace(m.ExecPath) != "" {
		return filepath.Dir(m.ExecPath)
	}
	exe := m.executablePath()
	dir := filepath.Dir(exe)
	// When invoked via `go run`, os.Executable() lives under `<TempDir>/go-build...`.
	// Fall back to current working directory in that development scenario.
	if strings.HasPrefix(filepath.Clean(dir), filepath.Clean(os.TempDir())) && strings.Contains(dir, "go-build") {
		if cwd, err := os.Getwd(); err == nil && cwd != "" {
			return cwd
		}
	}
	return dir
}

func (m *Manager) stateFilePath() string {
	return filepath.Join(m.executableDir(), managedStateFileName)
}

func (m *Manager) loadManagedState() (ManagedState, bool) {
	raw, err := os.ReadFile(m.stateFilePath())
	if err != nil {
		return ManagedState{}, false
	}
	var st ManagedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return ManagedState{}, false
	}
	return st, strings.TrimSpace(st.Dir) != ""
}

func (m *Manager) saveManagedState(st ManagedState) error {
	st.ServiceName = ServiceName
	st.UpdatedAt = time.Now().Format(time.RFC3339)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.stateFilePath(), raw, 0o600)
}

// ResolveCPADir determines the target CPA directory:
//  1. Explicit -d flag (resolved to absolute path)
//  2. Previously saved state from `cpa setup`
//  3. Default: `<dir-of-cpa-pool-executable>/cpa`
func (m *Manager) ResolveCPADir(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return filepath.Abs(strings.TrimSpace(explicit))
	}
	if st, ok := m.loadManagedState(); ok {
		return filepath.Abs(st.Dir)
	}
	return filepath.Abs(filepath.Join(m.executableDir(), "cpa"))
}

func (m *Manager) stepStart(idx, total int, label string) {
	fmt.Fprintf(m.out(), "[%d/%d] %s ... ", idx, total, label)
}

func (m *Manager) stepOK(detail string) {
	if strings.TrimSpace(detail) == "" {
		fmt.Fprintln(m.out(), "OK")
		return
	}
	fmt.Fprintf(m.out(), "OK (%s)\n", detail)
}

func (m *Manager) stepSkip(detail string) {
	badge := m.t("跳过", "SKIP")
	if strings.TrimSpace(detail) == "" {
		fmt.Fprintln(m.out(), badge)
		return
	}
	fmt.Fprintf(m.out(), "%s (%s)\n", badge, detail)
}

func (m *Manager) stepFail(detail string) {
	badge := m.t("失败", "FAIL")
	if strings.TrimSpace(detail) == "" {
		fmt.Fprintln(m.out(), badge)
		return
	}
	fmt.Fprintf(m.out(), "%s (%s)\n", badge, detail)
}

func (m *Manager) serviceManager(cpaDir string) (ServiceManager, error) {
	if m.Service != nil {
		return m.Service, nil
	}
	cpaBin := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	cfgPath := filepath.Join(cpaDir, "config.yaml")
	logDir := filepath.Join(cpaDir, "logs")
	spec := ServiceSpec{
		Name:        ServiceName,
		Label:       "com.cpapool.cpa",
		DisplayName: "CPA-Pool Managed CLIProxyAPI",
		Description: "CLIProxyAPI service managed independently by cpa-pool",
		WorkDir:     cpaDir,
		ExecPath:    cpaBin,
		ExecArgs:    []string{"-config", cfgPath},
		LogDir:      logDir,
		PIDFile:     filepath.Join(cpaDir, "cpa.pid"),
		LogFile:     filepath.Join(logDir, "cpa.log"),
		WrapperExe:  m.executablePath(),
		WrapperArgs: []string{"cpa", "_winservice", "-d", cpaDir},
	}
	return newPlatformServiceManager(spec)
}

func (m *Manager) Setup(ctx context.Context, opts SetupOptions) error {
	cpaDir, err := m.ResolveCPADir(opts.Dir)
	if err != nil {
		return err
	}
	configPath := filepath.Join(cpaDir, "config.yaml")
	cfgHost, cfgPort, _ := ReadHostPortFromConfig(configPath)

	host := strings.TrimSpace(opts.Host)
	if host == "" {
		if existingHost := strings.TrimSpace(cfgHost); existingHost != "" {
			host = existingHost
		} else {
			host = DefaultHost
		}
	}
	port := opts.Port
	if !opts.PortExplicit && port == 0 {
		if cfgPort >= 1 && cfgPort <= 65535 {
			port = cfgPort
		} else {
			port = DefaultPort
		}
	}
	if port < 1 || port > 65535 {
		return errors.New(m.tf("无效端口 %d（范围 1-65535）", "invalid port %d (range 1-65535)", port))
	}

	m.stepStart(1, 5, m.t("检查托管目录与服务环境", "Checking managed directory and service backend"))
	pluginsDir := filepath.Join(cpaDir, "plugins")
	authsDir := filepath.Join(cpaDir, "auths")
	logsDir := filepath.Join(cpaDir, "logs")
	for _, d := range []string{cpaDir, pluginsDir, authsDir, logsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("创建目录 %s 失败: %w", "failed to create directory %s: %w"), d, err)
		}
	}
	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	m.stepOK(fmt.Sprintf("%s, %s:%d, %s", cpaDir, host, port, svc.Backend()))

	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))

	// Step 2: Check CPA binary and version match against recommended version.
	m.stepStart(2, 5, m.tf("检查 CPA 程序（推荐 v%s）", "Checking CPA binary (recommended v%s)", RecommendedCPAVersion))
	needDownload := false
	keepVersion := ""
	if _, statErr := os.Stat(binPath); os.IsNotExist(statErr) {
		fmt.Fprintln(m.out(), m.tf("未安装，准备下载 v%s", "not installed, downloading v%s", RecommendedCPAVersion))
		needDownload = true
	} else if statErr != nil {
		m.stepFail(statErr.Error())
		return statErr
	} else {
		installedVer, verErr := DetectInstalledCPAVersion(ctx, binPath)
		if verErr != nil {
			fmt.Fprintln(m.out(), m.t("已存在但无法识别版本", "found existing binary with unknown version"))
			if opts.AutoConfirm || m.confirm(m.tf("是否更换为推荐版本 v%s？", "Replace with recommended version v%s?", RecommendedCPAVersion)) {
				needDownload = true
			}
		} else if NormalizeVersion(installedVer) != RecommendedCPAVersion {
			fmt.Fprintln(m.out(), m.tf("当前 v%s != 推荐 v%s", "current v%s != recommended v%s", installedVer, RecommendedCPAVersion))
			if opts.AutoConfirm || m.confirm(m.tf("是否更换为推荐版本 v%s？", "Replace with recommended version v%s?", RecommendedCPAVersion)) {
				needDownload = true
			} else {
				keepVersion = installedVer
				fmt.Fprintln(m.out(), m.tf("      保留当前版本 v%s", "      keeping current version v%s", installedVer))
			}
		} else {
			keepVersion = installedVer
			m.stepOK(m.tf("已安装推荐版本 v%s", "recommended v%s installed", installedVer))
		}
	}

	wasRunning := false
	if st, stErr := svc.Status(ctx); stErr == nil && st.Running {
		wasRunning = true
	}

	if needDownload {
		if wasRunning {
			if stopErr := svc.Stop(ctx); stopErr != nil {
				return fmt.Errorf(m.t("停止服务失败: %w", "failed to stop service: %w"), stopErr)
			}
		}
		if _, err := m.DownloadAndInstallCPA(ctx, RecommendedCPAVersion, nil, binPath); err != nil {
			return err
		}
		fmt.Fprintln(m.out(), m.tf("      已安装 CLIProxyAPI v%s", "      installed CLIProxyAPI v%s", RecommendedCPAVersion))
	} else if keepVersion == "" {
		// Unrecognized version kept by user.
		fmt.Fprintln(m.out(), m.t("      保留现有 CPA 程序", "      keeping existing CPA binary"))
	}

	// Step 3: Sync settings with cpa-pool DB and install router plugin.
	m.stepStart(3, 5, m.t("安装路由插件并同步配置", "Installing router plugin and syncing config"))
	var syncRes backendApp.ManagedCPASyncResult
	if !m.SkipAppDBSync {
		syncRes, err = backendApp.EnsureManagedCPASync(ctx, backendApp.ManagedCPASyncRequest{
			Host: host,
			Port: port,
		})
		if err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("同步 cpa-pool 配置失败: %w", "failed to sync cpa-pool settings: %w"), err)
		}
	}
	pluginPath, pluginSrc, err := m.InstallRouterPluginBinary(ctx, pluginsDir, syncRes.RepoRoot, false)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	m.stepOK(fmt.Sprintf("%s (%s)", filepath.Base(pluginPath), pluginSrc))

	// Step 4: Write or merge CPA config.yaml.
	m.stepStart(4, 5, m.t("写入 CPA 配置文件", "Writing CPA config.yaml"))
	created, err := EnsureCPAConfig(configPath, CPAConfigParams{
		Host:                host,
		Port:                port,
		PluginsDir:          pluginsDir,
		AuthsDir:            authsDir,
		ManagementKey:       syncRes.ManagementKey,
		RulesURL:            syncRes.RulesURL,
		SyncToken:           syncRes.SyncToken,
		DefaultAllowUnbound: syncRes.DefaultAllowUnbound,
		PollIntervalSeconds: 15,
	})
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	if created {
		m.stepOK(m.tf("已新建 %s", "created %s", configPath))
	} else {
		m.stepOK(m.tf("已合并更新 %s", "updated %s", configPath))
	}

	// Step 5: Install independent OS service `cpa-pool-cpa` and start it.
	m.stepStart(5, 5, m.tf("注册并启动 %s 服务", "Registering and starting %s service", ServiceName))
	if err := svc.Install(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("安装系统服务 %s 失败: %w", "failed to install service %s: %w"), ServiceName, err)
	}
	_ = m.saveManagedState(ManagedState{
		Dir:            cpaDir,
		Host:           host,
		Port:           port,
		ServiceBackend: svc.Backend(),
	})

	if !opts.SkipStart {
		if wasRunning {
			if err := svc.Restart(ctx); err != nil {
				m.stepFail(err.Error())
				return fmt.Errorf(m.t("重启服务 %s 失败: %w", "failed to restart service %s: %w"), ServiceName, err)
			}
		} else {
			if err := svc.Start(ctx); err != nil {
				m.stepFail(err.Error())
				return fmt.Errorf(m.t("启动服务 %s 失败: %w", "failed to start service %s: %w"), ServiceName, err)
			}
		}
		if healthy, liveVer := m.waitHTTPReady(ctx, host, port, 8*time.Second); healthy {
			if liveVer != "" {
				m.stepOK(m.tf("%s, HTTP 就绪, CPA v%s", "%s, HTTP ready, CPA v%s", svc.Backend(), liveVer))
			} else {
				m.stepOK(m.tf("%s, HTTP 就绪 %s", "%s, HTTP ready %s", svc.Backend(), probeHostPort(host, port)))
			}
		} else {
			m.stepOK(m.tf("%s, 已触发启动", "%s, start requested", svc.Backend()))
		}
	} else {
		m.stepOK(m.tf("%s, 已注册", "%s, registered", svc.Backend()))
	}

	return nil
}

func (m *Manager) InstallPlugin(ctx context.Context, explicitDir string, force bool) error {
	m.stepStart(1, 3, m.t("检查托管 CPA 目录与同步配置", "Checking managed CPA directory and sync settings"))
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	pluginsDir := filepath.Join(cpaDir, "plugins")
	configPath := filepath.Join(cpaDir, "config.yaml")

	host, port, _ := ReadHostPortFromConfig(configPath)
	if host == "" {
		host = DefaultHost
	}
	if port <= 0 {
		port = DefaultPort
	}
	var syncRes backendApp.ManagedCPASyncResult
	if !m.SkipAppDBSync {
		syncRes, err = backendApp.EnsureManagedCPASync(ctx, backendApp.ManagedCPASyncRequest{
			Host:           host,
			Port:           port,
			PreserveCPAURL: true,
		})
		if err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("读取 cpa-pool 路由同步配置失败: %w", "failed to read cpa-pool router sync settings: %w"), err)
		}
	}
	m.stepOK(cpaDir)

	m.stepStart(2, 3, m.t("检查并安装 cpa-pool-router 插件", "Checking and installing cpa-pool-router plugin"))
	pluginPath, pluginSrc, err := m.InstallRouterPluginBinary(ctx, pluginsDir, syncRes.RepoRoot, force)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	m.stepOK(fmt.Sprintf("%s (%s)", filepath.Base(pluginPath), pluginSrc))

	m.stepStart(3, 3, m.t("写入插件配置到 config.yaml", "Writing plugin config to config.yaml"))
	if err := EnsurePluginConfigInYAML(configPath, CPAConfigParams{
		Host:                host,
		Port:                port,
		PluginsDir:          pluginsDir,
		AuthsDir:            filepath.Join(cpaDir, "auths"),
		ManagementKey:       syncRes.ManagementKey,
		RulesURL:            syncRes.RulesURL,
		SyncToken:           syncRes.SyncToken,
		DefaultAllowUnbound: syncRes.DefaultAllowUnbound,
		PollIntervalSeconds: 15,
	}); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("更新插件配置失败: %w", "failed to update plugin config: %w"), err)
	}
	m.stepOK(configPath)

	if svc, svcErr := m.serviceManager(cpaDir); svcErr == nil {
		if st, stErr := svc.Status(ctx); stErr == nil && st.Running {
			fmt.Fprintln(m.out(), m.tf(
				"提示: %s 正在运行，请执行 `cpa-pool cpa restart` 重新加载插件。",
				"Note: %s is running; run `cpa-pool cpa restart` to reload the plugin.",
				ServiceName,
			))
		}
	}
	return nil
}

func (m *Manager) Status(ctx context.Context, explicitDir string) (StatusReport, error) {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return StatusReport{}, err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	configPath := filepath.Join(cpaDir, "config.yaml")
	pluginPath := filepath.Join(cpaDir, "plugins", PluginFileNameForOS(m.targetOS()))

	report := StatusReport{
		Dir:                cpaDir,
		BinaryPath:         binPath,
		ConfigPath:         configPath,
		RecommendedVersion: RecommendedCPAVersion,
		Host:               DefaultHost,
		Port:               DefaultPort,
		ServiceName:        ServiceName,
		PluginPath:         pluginPath,
	}

	if st, ok := m.loadManagedState(); ok && filepath.Clean(st.Dir) == filepath.Clean(cpaDir) {
		if st.Host != "" {
			report.Host = st.Host
		}
		if st.Port > 0 {
			report.Port = st.Port
		}
	}
	if cfgHost, cfgPort, ok := ReadHostPortFromConfig(configPath); ok {
		if cfgHost != "" {
			report.Host = cfgHost
		}
		if cfgPort > 0 {
			report.Port = cfgPort
		}
	}

	if info, err := os.Stat(binPath); err == nil && !info.IsDir() {
		report.BinaryExists = true
		if ver, verErr := DetectInstalledCPAVersion(ctx, binPath); verErr == nil {
			report.InstalledVersion = ver
			report.VersionMatches = NormalizeVersion(ver) == RecommendedCPAVersion
		}
	}
	if info, err := os.Stat(pluginPath); err == nil && !info.IsDir() && info.Size() > 0 {
		report.PluginInstalled = true
	}

	if svc, err := m.serviceManager(cpaDir); err == nil {
		report.ServiceBackend = svc.Backend()
		if st, stErr := svc.Status(ctx); stErr == nil {
			report.ServiceInstalled = st.Installed
			report.ServiceEnabled = st.Enabled
			report.ServiceRunning = st.Running
			report.ServicePID = st.PID
			report.ServiceDetail = st.Detail
		} else {
			report.ServiceDetail = stErr.Error()
		}
	}

	healthy, liveVer := m.probeHTTP(ctx, report.Host, report.Port)
	report.HTTPHealthy = healthy
	report.LiveCPAVersion = liveVer

	if healthy && !m.SkipAppDBSync {
		if syncRes, err := backendApp.ReadManagedCPASettings(ctx); err == nil && strings.TrimSpace(syncRes.ManagementKey) != "" {
			loaded, rulesVer, syncedOnce := m.probePluginStatus(ctx, report.Host, report.Port, syncRes.ManagementKey)
			report.PluginLoaded = &loaded
			report.PluginRulesVersion = rulesVer
			report.PluginSyncedOnce = syncedOnce
		}
	}

	return report, nil
}

// PrintCPAVersion prints the installed managed CPA version (and whether it matches the recommended version).
func (m *Manager) PrintCPAVersion(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	if info, statErr := os.Stat(binPath); statErr != nil || info.IsDir() {
		fmt.Fprintln(m.out(), m.tf("CPA 未安装 (推荐版本: v%s)", "CPA not installed (recommended: v%s)", RecommendedCPAVersion))
		return nil
	}
	ver, verErr := DetectInstalledCPAVersion(ctx, binPath)
	if verErr != nil || strings.TrimSpace(ver) == "" {
		fmt.Fprintln(m.out(), m.tf("CPA 版本未知 (推荐版本: v%s)", "CPA version unknown (recommended: v%s)", RecommendedCPAVersion))
		return nil
	}
	if NormalizeVersion(ver) == RecommendedCPAVersion {
		fmt.Fprintln(m.out(), m.tf("CPA v%s (推荐版本)", "CPA v%s (recommended)", ver))
	} else {
		fmt.Fprintln(m.out(), m.tf("CPA v%s (推荐: v%s)", "CPA v%s (recommended: v%s)", ver, RecommendedCPAVersion))
	}
	return nil
}

func (m *Manager) PrintStatus(r StatusReport) {
	w := m.out()
	fmt.Fprintf(w, m.t("托管目录:       %s\n", "Managed Dir:    %s\n"), r.Dir)
	if r.BinaryExists {
		verText := m.t("未知", "unknown")
		if r.InstalledVersion != "" {
			verText = "v" + r.InstalledVersion
			if r.VersionMatches {
				verText += m.t(" (推荐版本)", " (recommended)")
			} else {
				verText += m.tf(" (推荐: v%s)", " (recommended: v%s)", r.RecommendedVersion)
			}
		}
		fmt.Fprintf(w, m.t("CPA 程序:       %s (%s)\n", "CPA Binary:     %s (%s)\n"), r.BinaryPath, verText)
	} else {
		fmt.Fprintf(w, m.t("CPA 程序:       未安装 (推荐: v%s)\n", "CPA Binary:     not installed (recommended: v%s)\n"), r.RecommendedVersion)
	}

	stateText := m.t("未安装", "not installed")
	if r.ServiceRunning {
		stateText = m.t("运行中", "running")
		if r.ServicePID > 0 {
			stateText += fmt.Sprintf(" (PID %d)", r.ServicePID)
		}
	} else if r.ServiceInstalled {
		stateText = m.t("已停止", "stopped")
	}
	fmt.Fprintf(w, m.t("系统服务:       %s [%s] (%s)\n", "OS Service:     %s [%s] (%s)\n"), r.ServiceName, stateText, r.ServiceBackend)
	if r.ServiceDetail != "" {
		fmt.Fprintf(w, m.t("服务详情:       %s\n", "Service Detail: %s\n"), r.ServiceDetail)
	}

	httpText := m.t("不可达", "unreachable")
	if r.HTTPHealthy {
		httpText = m.t("正常", "healthy")
		if r.LiveCPAVersion != "" {
			httpText += " (CPA v" + r.LiveCPAVersion + ")"
		}
	}
	fmt.Fprintf(w, m.t("监听地址:       %s:%d (HTTP: %s)\n", "Listen Addr:    %s:%d (HTTP: %s)\n"), r.Host, r.Port, httpText)

	pluginText := m.t("未安装", "not installed")
	if r.PluginInstalled {
		pluginText = m.t("已安装", "installed")
		if r.PluginLoaded != nil {
			if *r.PluginLoaded {
				pluginText += m.tf(" / 已加载 (rules v%d, synced=%v)", " / loaded (rules v%d, synced=%v)", r.PluginRulesVersion, r.PluginSyncedOnce)
			} else {
				pluginText += m.t(" / 未加载", " / not loaded")
			}
		}
	}
	fmt.Fprintf(w, m.t("路由插件:       %s (%s)\n", "Router Plugin:  %s (%s)\n"), pluginText, r.PluginPath)
}

func (m *Manager) InstallService(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	configPath := filepath.Join(cpaDir, "config.yaml")
	pluginPath := filepath.Join(cpaDir, "plugins", PluginFileNameForOS(m.targetOS()))

	m.stepStart(1, 4, m.t("检查 CPA 程序与版本", "Checking CPA binary and version"))
	if info, statErr := os.Stat(binPath); statErr != nil || info.IsDir() {
		m.stepFail(m.tf("未找到 %s", "not found: %s", binPath))
		return errors.New(m.tf("未找到 CPA 可执行文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA binary not found (%s); run `cpa-pool cpa setup` first", binPath))
	}
	verSummary := m.t("版本未知", "version unknown")
	if ver, verErr := DetectInstalledCPAVersion(ctx, binPath); verErr == nil {
		if NormalizeVersion(ver) == RecommendedCPAVersion {
			verSummary = m.tf("v%s 推荐版本", "v%s recommended", ver)
		} else {
			verSummary = m.tf("v%s, 推荐 v%s", "v%s, recommended v%s", ver, RecommendedCPAVersion)
		}
	}
	m.stepOK(verSummary)

	m.stepStart(2, 4, m.t("检查配置文件与路由插件", "Checking config.yaml and router plugin"))
	if info, statErr := os.Stat(configPath); statErr != nil || info.IsDir() {
		m.stepFail(m.t("未找到 config.yaml", "config.yaml not found"))
		return errors.New(m.tf("未找到 CPA 配置文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA config not found (%s); run `cpa-pool cpa setup` first", configPath))
	}
	host, port, _ := ReadHostPortFromConfig(configPath)
	if host == "" {
		host = DefaultHost
	}
	if port <= 0 {
		port = DefaultPort
	}
	pluginNote := m.t("插件未安装", "plugin missing")
	if info, statErr := os.Stat(pluginPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
		pluginNote = m.t("插件已就绪", "plugin ready")
	}
	m.stepOK(fmt.Sprintf("%s:%d, %s", host, port, pluginNote))

	m.stepStart(3, 4, m.tf("检查 %s 服务状态", "Checking %s service status", ServiceName))
	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		m.stepFail(err.Error())
		return err
	}
	if st, stErr := svc.Status(ctx); stErr == nil && st.Installed {
		m.stepOK(m.tf("%s, 已安装（将更新）", "%s, installed (updating)", svc.Backend()))
	} else {
		m.stepOK(m.tf("%s, 首次安装", "%s, fresh install", svc.Backend()))
	}

	m.stepStart(4, 4, m.tf("注册 %s 系统服务", "Registering %s OS service", ServiceName))
	if err := svc.Install(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("安装系统服务 %s 失败: %w", "failed to install service %s: %w"), ServiceName, err)
	}
	_ = m.saveManagedState(ManagedState{
		Dir:            cpaDir,
		Host:           host,
		Port:           port,
		ServiceBackend: svc.Backend(),
	})
	m.stepOK(svc.Backend())
	return nil
}

func (m *Manager) UninstallService(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		return err
	}

	m.stepStart(1, 3, m.tf("检查 %s 服务状态", "Checking %s service status", ServiceName))
	st, stErr := svc.Status(ctx)
	if stErr != nil {
		m.stepFail(stErr.Error())
		return fmt.Errorf(m.t("查询 %s 服务状态失败: %w", "failed to query %s status: %w"), ServiceName, stErr)
	}
	if !st.Installed && !st.Running {
		m.stepSkip(m.t("未安装，无需卸载", "not installed"))
		_ = os.Remove(m.stateFilePath())
		return nil
	}
	m.stepOK(fmt.Sprintf("%s, running=%v", svc.Backend(), st.Running))

	m.stepStart(2, 3, m.tf("停止 %s 服务", "Stopping %s service", ServiceName))
	if st.Running {
		if err := svc.Stop(ctx); err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("卸载前停止 %s 失败: %w", "failed to stop %s before uninstall: %w"), ServiceName, err)
		}
		m.stepOK(m.t("已停止", "stopped"))
	} else {
		m.stepSkip(m.t("已处于停止状态", "already stopped"))
	}

	m.stepStart(3, 3, m.tf("卸载 %s 系统服务", "Uninstalling %s OS service", ServiceName))
	if err := svc.Uninstall(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("卸载 %s 服务失败: %w", "failed to uninstall %s service: %w"), ServiceName, err)
	}
	_ = os.Remove(m.stateFilePath())
	m.stepOK(m.tf("已卸载，目录与配置已保留: %s", "uninstalled, files kept at: %s", cpaDir))
	return nil
}

func (m *Manager) Start(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	configPath := filepath.Join(cpaDir, "config.yaml")

	m.stepStart(1, 3, m.t("检查 CPA 程序与配置", "Checking CPA binary and config"))
	if info, statErr := os.Stat(binPath); statErr != nil || info.IsDir() {
		m.stepFail(m.t("未找到程序", "binary missing"))
		return errors.New(m.tf("未找到 CPA 可执行文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA binary not found (%s); run `cpa-pool cpa setup` first", binPath))
	}
	if info, statErr := os.Stat(configPath); statErr != nil || info.IsDir() {
		m.stepFail(m.t("未找到 config.yaml", "config.yaml missing"))
		return errors.New(m.tf("未找到 CPA 配置文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA config not found (%s); run `cpa-pool cpa setup` first", configPath))
	}
	host, port, _ := ReadHostPortFromConfig(configPath)
	if host == "" {
		host = DefaultHost
	}
	if port <= 0 {
		port = DefaultPort
	}
	m.stepOK(fmt.Sprintf("%s:%d", host, port))

	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		return err
	}
	m.stepStart(2, 3, m.tf("检查 %s 服务状态", "Checking %s service status", ServiceName))
	if st, stErr := svc.Status(ctx); stErr == nil {
		if st.Running {
			m.stepSkip(m.tf("已在运行中 (PID %d)", "already running (PID %d)", st.PID))
			return nil
		}
		if !st.Installed {
			m.stepFail(m.t("服务未安装", "service not installed"))
			return errors.New(m.tf(
				"未检测到已安装的 %s 服务，请先执行 `cpa-pool cpa install service` 或 `cpa-pool cpa setup`",
				"%s service is not installed; run `cpa-pool cpa install service` or `cpa-pool cpa setup` first",
				ServiceName,
			))
		}
	}
	m.stepOK(svc.Backend())

	m.stepStart(3, 3, m.tf("启动 %s 服务", "Starting %s service", ServiceName))
	if err := svc.Start(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("启动 %s 失败: %w", "failed to start %s: %w"), ServiceName, err)
	}
	if healthy, liveVer := m.waitHTTPReady(ctx, host, port, 5*time.Second); healthy {
		if liveVer != "" {
			m.stepOK(m.tf("HTTP 就绪, CPA v%s", "HTTP ready, CPA v%s", liveVer))
		} else {
			m.stepOK(m.tf("HTTP 就绪 %s", "HTTP ready %s", probeHostPort(host, port)))
		}
	} else {
		m.stepOK(m.t("已启动", "started"))
	}
	return nil
}

func (m *Manager) Stop(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		return err
	}
	m.stepStart(1, 2, m.tf("检查 %s 服务状态", "Checking %s service status", ServiceName))
	if st, stErr := svc.Status(ctx); stErr == nil {
		if !st.Installed && !st.Running {
			m.stepSkip(m.t("未安装且未运行", "not installed and not running"))
			return nil
		}
		if !st.Running {
			m.stepSkip(m.t("已处于停止状态", "already stopped"))
			return nil
		}
		m.stepOK(m.tf("运行中 (PID %d)", "running (PID %d)", st.PID))
	} else {
		m.stepOK(svc.Backend())
	}

	m.stepStart(2, 2, m.tf("停止 %s 服务", "Stopping %s service", ServiceName))
	if err := svc.Stop(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("停止 %s 失败: %w", "failed to stop %s: %w"), ServiceName, err)
	}
	m.stepOK(m.t("已停止", "stopped"))
	return nil
}

func (m *Manager) Restart(ctx context.Context, explicitDir string) error {
	cpaDir, err := m.ResolveCPADir(explicitDir)
	if err != nil {
		return err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))
	configPath := filepath.Join(cpaDir, "config.yaml")

	m.stepStart(1, 3, m.t("检查 CPA 程序与配置", "Checking CPA binary and config"))
	if info, statErr := os.Stat(binPath); statErr != nil || info.IsDir() {
		m.stepFail(m.t("未找到程序", "binary missing"))
		return errors.New(m.tf("未找到 CPA 可执行文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA binary not found (%s); run `cpa-pool cpa setup` first", binPath))
	}
	if info, statErr := os.Stat(configPath); statErr != nil || info.IsDir() {
		m.stepFail(m.t("未找到 config.yaml", "config.yaml missing"))
		return errors.New(m.tf("未找到 CPA 配置文件 (%s)，请先执行 `cpa-pool cpa setup`", "CPA config not found (%s); run `cpa-pool cpa setup` first", configPath))
	}
	host, port, _ := ReadHostPortFromConfig(configPath)
	if host == "" {
		host = DefaultHost
	}
	if port <= 0 {
		port = DefaultPort
	}
	m.stepOK(fmt.Sprintf("%s:%d", host, port))

	svc, err := m.serviceManager(cpaDir)
	if err != nil {
		return err
	}
	m.stepStart(2, 3, m.tf("检查 %s 服务状态", "Checking %s service status", ServiceName))
	if st, stErr := svc.Status(ctx); stErr == nil && !st.Installed {
		m.stepFail(m.t("服务未安装", "service not installed"))
		return errors.New(m.tf(
			"未检测到已安装的 %s 服务，请先执行 `cpa-pool cpa install service` 或 `cpa-pool cpa setup`",
			"%s service is not installed; run `cpa-pool cpa install service` or `cpa-pool cpa setup` first",
			ServiceName,
		))
	}
	m.stepOK(svc.Backend())

	m.stepStart(3, 3, m.tf("重启 %s 服务", "Restarting %s service", ServiceName))
	if err := svc.Restart(ctx); err != nil {
		m.stepFail(err.Error())
		return fmt.Errorf(m.t("重启 %s 失败: %w", "failed to restart %s: %w"), ServiceName, err)
	}
	if healthy, liveVer := m.waitHTTPReady(ctx, host, port, 5*time.Second); healthy {
		if liveVer != "" {
			m.stepOK(m.tf("HTTP 就绪, CPA v%s", "HTTP ready, CPA v%s", liveVer))
		} else {
			m.stepOK(m.tf("HTTP 就绪 %s", "HTTP ready %s", probeHostPort(host, port)))
		}
	} else {
		m.stepOK(m.t("已重启", "restarted"))
	}
	return nil
}

func (m *Manager) Update(ctx context.Context, opts UpdateOptions) error {
	cpaDir, err := m.ResolveCPADir(opts.Dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cpaDir, 0o755); err != nil {
		return err
	}
	binPath := filepath.Join(cpaDir, CPABinaryNameForOS(m.targetOS()))

	m.stepStart(1, 4, m.t("解析目标 CPA 版本", "Resolving target CPA version"))
	var targetVer string
	var preloaded *githubRelease
	switch strings.ToLower(strings.TrimSpace(opts.Mode)) {
	case "default":
		targetVer = RecommendedCPAVersion
		m.stepOK(m.tf("推荐版本 v%s", "recommended v%s", targetVer))
	case "lts":
		v, rel, err := m.ResolveLatestCPAVersion(ctx)
		if err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("查询最新 CPA 版本失败: %w", "failed to query latest CPA release: %w"), err)
		}
		targetVer = v
		preloaded = rel
		m.stepOK(m.tf("最新版本 v%s", "latest v%s", targetVer))
	case "version":
		targetVer = NormalizeVersion(opts.Version)
		if targetVer == "" {
			m.stepFail(m.t("版本号为空", "empty version"))
			return errors.New(m.t("请通过 -v 指定版本号，例如: cpa-pool cpa update -v 8.1.18", "please specify a version with -v, e.g. cpa-pool cpa update -v 8.1.18"))
		}
		m.stepOK(m.tf("指定版本 v%s", "requested v%s", targetVer))
	default:
		m.stepFail(m.t("无效模式", "invalid mode"))
		return errors.New(m.tf("不支持的更新模式 %q（请使用 -v <x.x.x>、lts 或 default）", "unsupported update mode %q (use -v <x.x.x>, lts, or default)", opts.Mode))
	}

	m.stepStart(2, 4, m.t("检查当前已安装版本", "Checking installed CPA version"))
	installed, _ := DetectInstalledCPAVersion(ctx, binPath)
	if !opts.Force && installed != "" && NormalizeVersion(installed) == targetVer {
		m.stepSkip(m.tf("已是 v%s，无需更新", "already on v%s", targetVer))
		return nil
	}
	if installed != "" {
		m.stepOK(fmt.Sprintf("v%s -> v%s", installed, targetVer))
	} else {
		m.stepOK(m.tf("未安装 -> v%s", "not installed -> v%s", targetVer))
	}

	m.stepStart(3, 4, m.tf("检查 %s 服务状态并准备替换", "Checking %s service status before replacing", ServiceName))
	svc, svcErr := m.serviceManager(cpaDir)
	wasRunning := false
	if svcErr == nil {
		if st, stErr := svc.Status(ctx); stErr == nil && st.Running {
			wasRunning = true
		}
	}
	if wasRunning {
		if err := svc.Stop(ctx); err != nil {
			m.stepFail(err.Error())
			return fmt.Errorf(m.t("更新前停止服务失败: %w", "failed to stop service before update: %w"), err)
		}
		m.stepOK(m.t("已暂停运行中的服务", "stopped running service"))
	} else {
		m.stepOK(m.t("服务未运行", "service not running"))
	}

	m.stepStart(4, 4, m.tf("下载并替换 CPA v%s", "Downloading and replacing CPA v%s", targetVer))
	if _, err := m.DownloadAndInstallCPA(ctx, targetVer, preloaded, binPath); err != nil {
		m.stepFail(err.Error())
		if wasRunning {
			_ = svc.Start(ctx)
		}
		return err
	}
	if wasRunning {
		if err := svc.Start(ctx); err != nil {
			m.stepFail(m.tf("替换成功但重启失败: %s", "replaced but failed to restart: %s", err.Error()))
			return fmt.Errorf(m.t("更新后启动服务失败: %w", "failed to restart service after update: %w"), err)
		}
		m.stepOK(m.tf("已更新至 v%s 并重启服务", "updated to v%s and restarted service", targetVer))
	} else {
		m.stepOK(m.tf("已更新至 v%s", "updated to v%s", targetVer))
	}
	return nil
}

func (m *Manager) confirm(question string) bool {
	fmt.Fprintf(m.out(), "%s [y/N]: ", question)
	reader := bufio.NewReader(m.in())
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func probeHostPort(host string, port int) string {
	h := strings.TrimSpace(host)
	if h == "" || h == "0.0.0.0" || h == "::" || h == "[::]" {
		h = "127.0.0.1"
	}
	if port <= 0 {
		port = DefaultPort
	}
	return net.JoinHostPort(h, fmt.Sprintf("%d", port))
}

func (m *Manager) probeHTTP(ctx context.Context, host string, port int) (bool, string) {
	url := "http://" + probeHostPort(host, port) + "/"
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, ""
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	liveVer := NormalizeVersion(resp.Header.Get("X-CPA-VERSION"))
	return resp.StatusCode >= 200 && resp.StatusCode < 500, liveVer
}

func (m *Manager) waitHTTPReady(ctx context.Context, host string, port int, timeout time.Duration) (bool, string) {
	if m.SkipHTTPWait {
		return false, ""
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok, ver := m.probeHTTP(ctx, host, port); ok {
			return true, ver
		}
		select {
		case <-ctx.Done():
			return false, ""
		case <-time.After(300 * time.Millisecond):
		}
	}
	return false, ""
}

func (m *Manager) probePluginStatus(ctx context.Context, host string, port int, mgmtKey string) (loaded bool, rulesVersion int64, syncedOnce bool) {
	url := "http://" + probeHostPort(host, port) + "/v0/management/plugins/" + RouterPluginName + "/status"
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, 0, false
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, 0, false
	}
	var payload struct {
		RulesVersion int64 `json:"rules_version"`
		SyncedOnce   bool  `json:"synced_once"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return true, 0, false
	}
	return true, payload.RulesVersion, payload.SyncedOnce
}

func SupportedOS() bool {
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
		return true
	default:
		return false
	}
}
