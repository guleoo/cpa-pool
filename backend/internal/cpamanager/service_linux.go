//go:build linux

package cpamanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func newPlatformServiceManager(spec ServiceSpec) (ServiceManager, error) {
	if _, err := exec.LookPath("systemctl"); err == nil && isSystemdRunning() {
		if os.Geteuid() == 0 {
			return &systemdServiceManager{spec: spec, userMode: false}, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, userErr := runCommand(ctx, "systemctl", "--user", "show-environment")
		cancel()
		if userErr == nil {
			return &systemdServiceManager{spec: spec, userMode: true}, nil
		}
	}
	return &linuxPIDServiceManager{spec: spec}, nil
}

func isSystemdRunning() bool {
	info, err := os.Stat("/run/systemd/system")
	return err == nil && info.IsDir()
}

type systemdServiceManager struct {
	spec     ServiceSpec
	userMode bool
}

func (s *systemdServiceManager) Backend() string {
	if s.userMode {
		return "systemd-user"
	}
	return "systemd-system"
}

func (s *systemdServiceManager) unitName() string {
	return s.spec.Name + ".service"
}

func (s *systemdServiceManager) unitFilePath() (string, error) {
	if !s.userMode {
		return filepath.Join("/etc/systemd/system", s.unitName()), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		home, hErr := os.UserHomeDir()
		if hErr != nil {
			return "", hErr
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return filepath.Join(cfgDir, "systemd", "user", s.unitName()), nil
}

func (s *systemdServiceManager) systemctl(ctx context.Context, args ...string) (string, error) {
	fullArgs := args
	if s.userMode {
		fullArgs = append([]string{"--user"}, args...)
	}
	return runCommand(ctx, "systemctl", fullArgs...)
}

func (s *systemdServiceManager) renderUnit() string {
	wantedBy := "multi-user.target"
	if s.userMode {
		wantedBy = "default.target"
	}
	execParts := make([]string, 0, len(s.spec.ExecArgs)+1)
	execParts = append(execParts, quoteSystemdArg(s.spec.ExecPath))
	for _, arg := range s.spec.ExecArgs {
		execParts = append(execParts, quoteSystemdArg(arg))
	}
	var envLines strings.Builder
	for _, kv := range s.spec.sortedEnvList() {
		fmt.Fprintf(&envLines, "Environment=%s\n", strconv.Quote(kv))
	}

	return fmt.Sprintf(`[Unit]
Description=%s
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=%s
%sExecStart=%s
Restart=on-failure
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=%s
`,
		s.spec.Description,
		quoteSystemdArg(s.spec.WorkDir),
		envLines.String(),
		strings.Join(execParts, " "),
		wantedBy,
	)
}

func quoteSystemdArg(p string) string {
	if strings.ContainsAny(p, " \t\"") {
		return strconv.Quote(p)
	}
	return p
}

func (s *systemdServiceManager) Install(ctx context.Context) error {
	unitPath, err := s.unitFilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, []byte(s.renderUnit()), 0o644); err != nil {
		return fmt.Errorf("write unit file %s: %w", unitPath, err)
	}
	if out, err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w (%s)", err, out)
	}
	if out, err := s.systemctl(ctx, "enable", s.unitName()); err != nil {
		return fmt.Errorf("systemctl enable %s: %w (%s)", s.unitName(), err, out)
	}
	return nil
}

func (s *systemdServiceManager) Uninstall(ctx context.Context) error {
	unitPath, err := s.unitFilePath()
	if err != nil {
		return err
	}
	_, _ = s.systemctl(ctx, "stop", s.unitName())
	_, _ = s.systemctl(ctx, "disable", s.unitName())
	if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove unit file %s: %w", unitPath, err)
	}
	if out, err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w (%s)", err, out)
	}
	_, _ = s.systemctl(ctx, "reset-failed", s.unitName())
	return nil
}

func (s *systemdServiceManager) Start(ctx context.Context) error {
	if out, err := s.systemctl(ctx, "start", s.unitName()); err != nil {
		return fmt.Errorf("systemctl start %s: %w (%s)", s.unitName(), err, out)
	}
	return nil
}

func (s *systemdServiceManager) Stop(ctx context.Context) error {
	if out, err := s.systemctl(ctx, "stop", s.unitName()); err != nil {
		return fmt.Errorf("systemctl stop %s: %w (%s)", s.unitName(), err, out)
	}
	return nil
}

func (s *systemdServiceManager) Restart(ctx context.Context) error {
	if out, err := s.systemctl(ctx, "restart", s.unitName()); err != nil {
		return fmt.Errorf("systemctl restart %s: %w (%s)", s.unitName(), err, out)
	}
	return nil
}

func (s *systemdServiceManager) Status(ctx context.Context) (ServiceStatus, error) {
	unitPath, err := s.unitFilePath()
	if err != nil {
		return ServiceStatus{}, err
	}
	_, statErr := os.Stat(unitPath)
	st := ServiceStatus{
		Installed: statErr == nil,
		Detail:    unitPath,
	}
	if !st.Installed {
		return st, nil
	}
	if out, err := s.systemctl(ctx, "is-enabled", s.unitName()); err == nil && strings.TrimSpace(out) == "enabled" {
		st.Enabled = true
	}
	if out, err := s.systemctl(ctx, "show", s.unitName(), "--property=ActiveState,MainPID"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			switch k {
			case "ActiveState":
				st.Running = v == "active" || v == "activating"
			case "MainPID":
				if pid, pErr := strconv.Atoi(v); pErr == nil && pid > 0 {
					st.PID = pid
				}
			}
		}
	}
	return st, nil
}

// linuxPIDServiceManager provides a clean detached background daemon fallback
// when systemd is unavailable (e.g., containers, WSL without systemd, non-systemd distros).
type linuxPIDServiceManager struct {
	spec ServiceSpec
}

func (p *linuxPIDServiceManager) Backend() string {
	return "linux-daemon"
}

func (p *linuxPIDServiceManager) Install(_ context.Context) error {
	if err := os.MkdirAll(p.spec.LogDir, 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf("name=%s\nexec=%s\nworkdir=%s\n", p.spec.Name, p.spec.ExecPath, p.spec.WorkDir)
	return os.WriteFile(p.spec.markerFilePath(), []byte(content), 0o600)
}

func (p *linuxPIDServiceManager) Uninstall(ctx context.Context) error {
	if err := p.Stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(p.spec.markerFilePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = os.Remove(p.spec.pidFilePath())
	return nil
}

func (p *linuxPIDServiceManager) Start(_ context.Context) error {
	if st, err := p.Status(context.Background()); err == nil && st.Running {
		return nil
	}
	if _, err := os.Stat(p.spec.ExecPath); err != nil {
		return fmt.Errorf("executable not found at %s: %w", p.spec.ExecPath, err)
	}
	if err := os.MkdirAll(p.spec.LogDir, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(p.spec.logFilePath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(p.spec.ExecPath, p.spec.ExecArgs...)
	cmd.Dir = p.spec.WorkDir
	if envList := p.spec.sortedEnvList(); len(envList) > 0 {
		cmd.Env = append(os.Environ(), envList...)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	_ = logFile.Close()
	return writePIDFile(p.spec.pidFilePath(), pid)
}

func (p *linuxPIDServiceManager) Stop(_ context.Context) error {
	pid, err := readPIDFile(p.spec.pidFilePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		_ = os.Remove(p.spec.pidFilePath())
		return nil
	}
	if !linuxProcessAlive(pid) {
		_ = os.Remove(p.spec.pidFilePath())
		return nil
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if !linuxProcessAlive(pid) {
			_ = os.Remove(p.spec.pidFilePath())
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	time.Sleep(200 * time.Millisecond)
	_ = os.Remove(p.spec.pidFilePath())
	return nil
}

func (p *linuxPIDServiceManager) Restart(ctx context.Context) error {
	if err := p.Stop(ctx); err != nil {
		return err
	}
	return p.Start(ctx)
}

func (p *linuxPIDServiceManager) Status(_ context.Context) (ServiceStatus, error) {
	_, markerErr := os.Stat(p.spec.markerFilePath())
	st := ServiceStatus{
		Installed: markerErr == nil,
		Enabled:   markerErr == nil,
		Detail:    "detached daemon (" + p.spec.pidFilePath() + ")",
	}
	pid, err := readPIDFile(p.spec.pidFilePath())
	if err == nil && linuxProcessAlive(pid) {
		st.Running = true
		st.PID = pid
		st.Installed = true
	}
	return st, nil
}

func linuxProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	if statRaw, rErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); rErr == nil {
		s := string(statRaw)
		if idx := strings.LastIndex(s, ")"); idx >= 0 && idx+2 < len(s) {
			if s[idx+2] == 'Z' {
				return false
			}
		}
	}
	return true
}
