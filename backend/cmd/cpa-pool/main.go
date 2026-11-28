package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"runtime/debug"
	"strconv"
	"strings"

	backendApp "cpa-pool/backend/internal/app"
	"cpa-pool/backend/internal/cpamanager"
	"cpa-pool/backend/internal/httpserver"
)

const defaultSoftMemoryLimitBytes int64 = 72 << 20 // 72 MiB soft cap to keep total RSS < 100MB on low-spec hosts.

func main() {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) == "" {
		debug.SetMemoryLimit(defaultSoftMemoryLimitBytes)
	}
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	command := ""
	if len(args) > 0 {
		command = strings.TrimSpace(args[0])
	}
	switch command {
	case "", "run":
		if _, err := backendAddr(); err != nil {
			return err
		}
		report, err := backendApp.Migrate(ctx)
		if err != nil {
			return fmt.Errorf("migrate before start: %w", err)
		}
		log.Printf("migration check completed: db_version=%d target_version=%d", report.CurrentVersion, report.TargetVersion)
		return serve(ctx)
	case "serve":
		return serve(ctx)
	case "migrate":
		report, err := backendApp.Migrate(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "migration completed: db=%s previous_version=%d current_version=%d target_version=%d\n", report.DBPath, report.PreviousVersion, report.CurrentVersion, report.TargetVersion)
		return nil
	case "doctor":
		report, err := backendApp.CheckStartup(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "ready: db=%s current_version=%d target_version=%d\n", report.DBPath, report.CurrentVersion, report.TargetVersion)
		return nil
	case "install":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RunPoolInstallCLI(ctx, args[1:])
	case "uninstall":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RunPoolUninstallCLI(ctx, args[1:])
	case "start":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.StartPoolService(ctx)
	case "restart":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RestartPoolService(ctx)
	case "stop":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.StopPoolService(ctx)
	case "status":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.PrintPoolStatus(ctx)
	case "update":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RunPoolUpdateCLI(ctx, args[1:])
	case "_winservice":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RunPoolWindowsService(ctx)
	case "cpa":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		return mgr.RunCLI(ctx, args[1:])
	case "-v", "--version", "version":
		mgr := cpamanager.NewManager(os.Stdin, stdout)
		mgr.PrintPoolVersion()
		return nil
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stdout)
		if cpamanager.DetectSystemLang() == cpamanager.LangZH {
			return fmt.Errorf("未知命令 %q", command)
		}
		return fmt.Errorf("unknown command %q", command)
	}
}

func serve(ctx context.Context) error {
	addr, err := backendAddr()
	if err != nil {
		return err
	}
	report, err := backendApp.CheckStartup(ctx)
	if err != nil {
		return fmt.Errorf("startup check failed: %w", err)
	}
	log.Printf("startup check passed: db_version=%d target_version=%d", report.CurrentVersion, report.TargetVersion)

	app, err := backendApp.NewWithOptions(ctx, backendApp.NewOptions{
		RequireReady:    true,
		StartBackground: true,
	})
	if err != nil {
		return fmt.Errorf("init app: %w", err)
	}
	defer app.Close()

	if err := httpserver.Run(ctx, httpserver.Config{
		Addr:    addr,
		Handler: app.Routes(),
	}); err != nil {
		return fmt.Errorf("server failed: %w", err)
	}
	return nil
}

func backendAddr() (string, error) {
	envName := "CPA_POOL_ADDR"
	addr := strings.TrimSpace(os.Getenv(envName))
	if addr == "" {
		if legacy := strings.TrimSpace(os.Getenv("CPA_HELPER_NEXT_ADDR")); legacy != "" {
			envName = "CPA_HELPER_NEXT_ADDR"
			addr = legacy
		} else if legacy2 := strings.TrimSpace(os.Getenv("CPA_HELPER_ADDR")); legacy2 != "" {
			envName = "CPA_HELPER_ADDR"
			addr = legacy2
		}
	}
	if addr == "" {
		addr = ":18317"
	}
	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid %s %q: use host:port or :port", envName, addr)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid %s %q: port must be between 1 and 65535", envName, addr)
	}
	return addr, nil
}

func printUsage(w io.Writer) {
	if cpamanager.DetectSystemLang() == cpamanager.LangZH {
		fmt.Fprint(w, `用法:
  cpa-pool                       执行数据库迁移并在前台启动服务
  cpa-pool serve                 仅执行只读检查并在前台启动服务
  cpa-pool migrate               执行数据库迁移并退出
  cpa-pool doctor                执行只读启动健康检查并退出
  cpa-pool -v                    显示 cpa-pool 版本

服务与更新 (cpa-pool):
  cpa-pool install service       检查环境并安装 cpa-pool 系统服务
  cpa-pool uninstall service     检查并卸载 cpa-pool 系统服务
  cpa-pool status                查看 cpa-pool 服务状态
  cpa-pool start                 启动 cpa-pool 服务
  cpa-pool restart               重启 cpa-pool 服务
  cpa-pool stop                  停止 cpa-pool 服务
  cpa-pool update -v <x.x.x>     更新 cpa-pool 至指定版本
  cpa-pool update lts            更新 cpa-pool 至最新稳定版

托管 CPA 服务 (cpa-pool-cpa):
  cpa-pool cpa <command> [...]   管理本地 CPA 服务（setup, status, install plugin/service, uninstall, start, restart, stop, update）
`)
		return
	}
	fmt.Fprint(w, `Usage:
  cpa-pool                       Run migrations, then start in foreground
  cpa-pool serve                 Start in foreground after read-only checks
  cpa-pool migrate               Run database migrations and exit
  cpa-pool doctor                Run read-only startup checks and exit
  cpa-pool -v                    Show cpa-pool version

Service & Update (cpa-pool):
  cpa-pool install service       Check environment and install cpa-pool service
  cpa-pool uninstall service     Check and uninstall cpa-pool service
  cpa-pool status                Show cpa-pool service status
  cpa-pool start                 Start cpa-pool service
  cpa-pool restart               Restart cpa-pool service
  cpa-pool stop                  Stop cpa-pool service
  cpa-pool update -v <x.x.x>     Update cpa-pool to a specific version
  cpa-pool update lts            Update cpa-pool to the latest release

Managed CPA (cpa-pool-cpa):
  cpa-pool cpa <command> [...]   Manage local CPA service (setup, status, install plugin/service, uninstall, start, restart, stop, update)
`)
}
