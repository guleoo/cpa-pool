package cpamanager

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// RunCLI parses and executes `cpa-pool cpa <subcommand> ...`.
func (m *Manager) RunCLI(ctx context.Context, args []string) error {
	if len(args) == 0 {
		m.printCPAUsage()
		return nil
	}
	sub := strings.TrimSpace(args[0])
	rest := args[1:]
	m.inheritPoolServiceEnv()

	switch sub {
	case "setup":
		return m.runSetupCLI(ctx, rest)
	case "status":
		return m.runStatusCLI(ctx, rest)
	case "install":
		return m.runInstallCLI(ctx, rest)
	case "uninstall":
		return m.runUninstallCLI(ctx, rest)
	case "start":
		return m.runLifecycleCLI(ctx, "start", rest)
	case "restart":
		return m.runLifecycleCLI(ctx, "restart", rest)
	case "stop":
		return m.runLifecycleCLI(ctx, "stop", rest)
	case "update":
		return m.runUpdateCLI(ctx, rest)
	case "-v", "--version", "version":
		return m.runVersionCLI(ctx, rest)
	case "_winservice":
		return m.runWinServiceCLI(ctx, rest)
	case "help", "-h", "--help":
		m.printCPAUsage()
		return nil
	default:
		m.printCPAUsage()
		return errors.New(m.tf("未知的 cpa 子命令 %q", "unknown cpa command %q", sub))
	}
}

func hasLongHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" {
			return true
		}
	}
	return false
}

func (m *Manager) runSetupCLI(ctx context.Context, args []string) error {
	if hasLongHelp(args) {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool cpa setup [-d <目录>] [-h <主机>] [-p <端口>] [-y]

参数:
  -d string   托管 CPA 目录（默认: <cpa-pool 同级目录>/cpa）
  -h string   CPA 监听地址（默认沿用现有配置或 0.0.0.0）
  -p int      CPA 监听端口（默认沿用现有配置或 8317）
  -y          自动确认交互提示（例如替换非推荐版本 CPA）
`, `Usage:
  cpa-pool cpa setup [-d <dir>] [-h <host>] [-p <port>] [-y]

Options:
  -d string   Managed CPA directory (default: <cpa-pool-dir>/cpa)
  -h string   CPA listen host (default: existing config or 0.0.0.0)
  -p int      CPA listen port (default: existing config or 8317)
  -y          Auto-confirm prompts (e.g. replacing non-recommended CPA version)
`))
		return nil
	}
	fs := flag.NewFlagSet("cpa setup", flag.ContinueOnError)
	fs.SetOutput(m.out())

	var opts SetupOptions
	fs.StringVar(&opts.Dir, "d", "", "Managed CPA directory (default: <cpa-pool-dir>/cpa)")
	fs.StringVar(&opts.Host, "h", "", "CPA listen host (default: existing config or 0.0.0.0)")
	fs.StringVar(&opts.Host, "host", "", "CPA listen host (default: existing config or 0.0.0.0)")
	fs.IntVar(&opts.Port, "p", 0, "CPA listen port (default: existing config or 8317)")
	fs.IntVar(&opts.Port, "port", 0, "CPA listen port (default: existing config or 8317)")
	fs.BoolVar(&opts.AutoConfirm, "y", false, "Auto-confirm interactive prompts")
	fs.BoolVar(&opts.AutoConfirm, "yes", false, "Auto-confirm interactive prompts")

	if err := fs.Parse(args); err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "p" || f.Name == "port" {
			opts.PortExplicit = true
		}
	})
	return m.Setup(ctx, opts)
}

func (m *Manager) runStatusCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("cpa status", flag.ContinueOnError)
	fs.SetOutput(m.out())
	var dir string
	fs.StringVar(&dir, "d", "", "Managed CPA directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	report, err := m.Status(ctx, dir)
	if err != nil {
		return err
	}
	m.PrintStatus(report)
	return nil
}

func (m *Manager) runVersionCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("cpa -v", flag.ContinueOnError)
	fs.SetOutput(m.out())
	var dir string
	fs.StringVar(&dir, "d", "", "Managed CPA directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	return m.PrintCPAVersion(ctx, dir)
}

func (m *Manager) runInstallCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool cpa install plugin [-d <目录>] [-f]
  cpa-pool cpa install service [-d <目录>]
`, `Usage:
  cpa-pool cpa install plugin [-d <dir>] [-f]
  cpa-pool cpa install service [-d <dir>]
`))
		return nil
	}
	target := strings.TrimSpace(args[0])
	switch target {
	case "plugin":
		fs := flag.NewFlagSet("cpa install plugin", flag.ContinueOnError)
		fs.SetOutput(m.out())
		var dir string
		var force bool
		fs.StringVar(&dir, "d", "", "Managed CPA directory")
		fs.BoolVar(&force, "f", false, "Force reinstall/rebuild plugin")
		fs.BoolVar(&force, "force", false, "Force reinstall/rebuild plugin")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return m.InstallPlugin(ctx, dir, force)
	case "service":
		fs := flag.NewFlagSet("cpa install service", flag.ContinueOnError)
		fs.SetOutput(m.out())
		var dir string
		fs.StringVar(&dir, "d", "", "Managed CPA directory")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		return m.InstallService(ctx, dir)
	default:
		return errors.New(m.tf("未知的安装目标 %q（支持: plugin, service）", "unknown install target %q (supported: plugin, service)", target))
	}
}

func (m *Manager) runUninstallCLI(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool cpa uninstall [-d <目录>]
  cpa-pool cpa uninstall service [-d <目录>]
`, `Usage:
  cpa-pool cpa uninstall [-d <dir>]
  cpa-pool cpa uninstall service [-d <dir>]
`))
		return nil
	}
	rest := args
	if len(rest) > 0 && strings.TrimSpace(rest[0]) == "service" {
		rest = rest[1:]
	}
	fs := flag.NewFlagSet("cpa uninstall", flag.ContinueOnError)
	fs.SetOutput(m.out())
	var dir string
	fs.StringVar(&dir, "d", "", "Managed CPA directory")
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	return m.UninstallService(ctx, dir)
}

func (m *Manager) runLifecycleCLI(ctx context.Context, action string, args []string) error {
	fs := flag.NewFlagSet("cpa "+action, flag.ContinueOnError)
	fs.SetOutput(m.out())
	var dir string
	fs.StringVar(&dir, "d", "", "Managed CPA directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch action {
	case "start":
		return m.Start(ctx, dir)
	case "stop":
		return m.Stop(ctx, dir)
	case "restart":
		return m.Restart(ctx, dir)
	default:
		return fmt.Errorf("unknown lifecycle action %q", action)
	}
}

func (m *Manager) runUpdateCLI(ctx context.Context, args []string) error {
	if len(args) == 0 || hasLongHelp(args) || args[0] == "help" || args[0] == "-h" {
		fmt.Fprint(m.out(), m.t(`用法:
  cpa-pool cpa update -v <x.x.x> [-d <目录>] [-f]   切换至指定版本 CPA
  cpa-pool cpa update lts [-d <目录>] [-f]          更新至最新稳定版 CPA
  cpa-pool cpa update default [-d <目录>] [-f]      切换至推荐版本 CPA
`, `Usage:
  cpa-pool cpa update -v <x.x.x> [-d <dir>] [-f]   Switch to a specific CPA version
  cpa-pool cpa update lts [-d <dir>] [-f]          Update to the latest CPA release
  cpa-pool cpa update default [-d <dir>] [-f]      Switch to the recommended CPA version
`))
		return nil
	}

	// Support both `update lts -d ./cpa` and `update -d ./cpa lts` and `update -v 8.1.18`.
	var opts UpdateOptions
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "lts" || tok == "default":
			if opts.Mode != "" {
				return errors.New(m.tf("重复指定更新目标 %q", "duplicate update target %q", tok))
			}
			opts.Mode = tok
		case strings.HasPrefix(tok, "-"):
			flagArgs = append(flagArgs, tok)
			if (tok == "-v" || tok == "--version" || tok == "-d") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		default:
			return errors.New(m.tf("未知的更新参数 %q（请使用 -v <x.x.x>、lts 或 default）", "unknown update argument %q (use -v <x.x.x>, lts, or default)", tok))
		}
	}

	fs := flag.NewFlagSet("cpa update", flag.ContinueOnError)
	fs.SetOutput(m.out())
	fs.StringVar(&opts.Dir, "d", "", "Managed CPA directory")
	fs.StringVar(&opts.Version, "v", "", "Target CPA version (e.g. 8.1.18)")
	fs.StringVar(&opts.Version, "version", "", "Target CPA version (e.g. 8.1.18)")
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
			return errors.New(m.t("不能同时指定 -v 与 lts/default", "cannot combine -v with lts/default"))
		}
		opts.Mode = "version"
	}
	if opts.Mode == "" {
		return errors.New(m.t("请指定更新目标：-v <x.x.x>、lts 或 default", "please specify an update target: -v <x.x.x>, lts, or default"))
	}
	return m.Update(ctx, opts)
}

func (m *Manager) runWinServiceCLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("cpa _winservice", flag.ContinueOnError)
	fs.SetOutput(m.out())
	var dir string
	fs.StringVar(&dir, "d", "", "Managed CPA directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cpaDir, err := m.ResolveCPADir(dir)
	if err != nil {
		return err
	}
	return RunWindowsService(ctx, cpaDir)
}

func (m *Manager) printCPAUsage() {
	printCPAUsageForLang(m.out(), m.lang())
}

func PrintCPAUsage(w io.Writer) {
	printCPAUsageForLang(w, DetectSystemLang())
}

func printCPAUsageForLang(w io.Writer, lang string) {
	if lang == LangZH {
		fmt.Fprintf(w, `用法:
  cpa-pool cpa setup [-d <目录>] [-h <主机>] [-p <端口>] [-y]
      检查/下载推荐版本 CPA (v%s)，配置 cpa-pool-router 插件并安装 %s 系统服务
  cpa-pool cpa status [-d <目录>]
      查看托管 CPA、系统服务与路由插件状态
  cpa-pool cpa -v [-d <目录>]
      查看托管 CPA 当前安装版本
  cpa-pool cpa install plugin [-d <目录>] [-f]
      单独检查并安装 cpa-pool-router 插件及配置
  cpa-pool cpa install service [-d <目录>]
      检查环境并单独注册 %s 系统服务
  cpa-pool cpa uninstall [-d <目录>]
      检查并卸载 %s 系统服务（保留程序、配置与凭证文件）
  cpa-pool cpa start [-d <目录>]
      检查并启动 %s 服务
  cpa-pool cpa restart [-d <目录>]
      检查并重启 %s 服务
  cpa-pool cpa stop [-d <目录>]
      检查并停止 %s 服务（独立于 cpa-pool 主进程）
  cpa-pool cpa update -v <x.x.x> [-d <目录>]
      切换至指定版本的 CPA
  cpa-pool cpa update lts [-d <目录>]
      更新至最新稳定版 CPA
  cpa-pool cpa update default [-d <目录>]
      切换至推荐版本 CPA (v%s)
`, RecommendedCPAVersion, ServiceName, ServiceName, ServiceName, ServiceName, ServiceName, ServiceName, RecommendedCPAVersion)
		return
	}
	fmt.Fprintf(w, `Usage:
  cpa-pool cpa setup [-d <dir>] [-h <host>] [-p <port>] [-y]
      Check/download recommended CPA (v%s), configure cpa-pool-router plugin, and install %s service
  cpa-pool cpa status [-d <dir>]
      Show managed CPA, OS service, and router plugin status
  cpa-pool cpa -v [-d <dir>]
      Show installed managed CPA version
  cpa-pool cpa install plugin [-d <dir>] [-f]
      Check and install cpa-pool-router plugin and config
  cpa-pool cpa install service [-d <dir>]
      Check environment and register %s OS service
  cpa-pool cpa uninstall [-d <dir>]
      Check and uninstall %s OS service (preserves binary, config, and auth files)
  cpa-pool cpa start [-d <dir>]
      Check and start %s service
  cpa-pool cpa restart [-d <dir>]
      Check and restart %s service
  cpa-pool cpa stop [-d <dir>]
      Check and stop %s service (independent of cpa-pool)
  cpa-pool cpa update -v <x.x.x> [-d <dir>]
      Switch CPA to a specific version
  cpa-pool cpa update lts [-d <dir>]
      Update CPA to the latest release
  cpa-pool cpa update default [-d <dir>]
      Switch CPA to the recommended version (v%s)
`, RecommendedCPAVersion, ServiceName, ServiceName, ServiceName, ServiceName, ServiceName, ServiceName, RecommendedCPAVersion)
}
