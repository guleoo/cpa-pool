//go:build windows

package cpamanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func newPlatformServiceManager(spec ServiceSpec) (ServiceManager, error) {
	if m, err := mgr.Connect(); err == nil {
		_ = m.Disconnect()
		return &windowsSCMServiceManager{spec: spec}, nil
	}
	return &windowsUserTaskServiceManager{spec: spec}, nil
}

type windowsSCMServiceManager struct {
	spec ServiceSpec
}

func (w *windowsSCMServiceManager) Backend() string {
	return "windows-scm"
}

func (w *windowsSCMServiceManager) Install(_ context.Context) error {
	if err := os.MkdirAll(w.spec.LogDir, 0o755); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows SCM (please run as Administrator): %w", err)
	}
	defer m.Disconnect()

	wrapperExe := w.spec.WrapperExe
	if wrapperExe == "" {
		wrapperExe = w.spec.ExecPath
	}
	wrapperArgs := w.spec.WrapperArgs
	if existing, err := m.OpenService(w.spec.Name); err == nil {
		cfg, cfgErr := existing.Config()
		if cfgErr == nil {
			cfg.DisplayName = w.spec.DisplayName
			cfg.Description = w.spec.Description
			cfg.StartType = mgr.StartAutomatic
			cfg.BinaryPathName = buildWindowsCmdLine(wrapperExe, wrapperArgs)
			if err := existing.UpdateConfig(cfg); err != nil {
				_ = existing.Close()
				return fmt.Errorf("update Windows service %s: %w", w.spec.Name, err)
			}
		}
		_ = existing.Close()
		return nil
	}

	s, err := m.CreateService(w.spec.Name, wrapperExe, mgr.Config{
		DisplayName: w.spec.DisplayName,
		Description: w.spec.Description,
		StartType:   mgr.StartAutomatic,
	}, wrapperArgs...)
	if err != nil {
		return fmt.Errorf("create Windows service %s: %w", w.spec.Name, err)
	}
	_ = s.Close()
	return nil
}

func (w *windowsSCMServiceManager) Uninstall(ctx context.Context) error {
	_ = w.Stop(ctx)
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(w.spec.Name)
	if err != nil {
		return nil
	}
	defer s.Close()
	return s.Delete()
}

func buildWindowsCmdLine(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, syscall.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func (w *windowsSCMServiceManager) Start(_ context.Context) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(w.spec.Name)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", w.spec.Name, err)
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && (st.State == svc.Running || st.State == svc.StartPending) {
		return nil
	}
	return s.Start()
}

func (w *windowsSCMServiceManager) Stop(_ context.Context) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(w.spec.Name)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", w.spec.Name, err)
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err == nil && st.State == svc.Stopped {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for Windows service %s to stop", w.spec.Name)
}

func (w *windowsSCMServiceManager) Restart(ctx context.Context) error {
	if err := w.Stop(ctx); err != nil {
		return err
	}
	return w.Start(ctx)
}

func (w *windowsSCMServiceManager) Status(_ context.Context) (ServiceStatus, error) {
	m, err := mgr.Connect()
	if err != nil {
		return ServiceStatus{}, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(w.spec.Name)
	if err != nil {
		return ServiceStatus{Installed: false, Detail: "Windows Service not registered"}, nil
	}
	defer s.Close()

	st := ServiceStatus{Installed: true, Detail: "Windows Service: " + w.spec.Name}
	if cfg, err := s.Config(); err == nil {
		st.Enabled = cfg.StartType == mgr.StartAutomatic
	}
	if q, err := s.Query(); err == nil {
		st.Running = q.State == svc.Running || q.State == svc.StartPending
		st.PID = int(q.ProcessId)
	}
	return st, nil
}

// RunWindowsService is the internal SCM entrypoint for `cpa-pool-cpa`.
func RunWindowsService(_ context.Context, cpaDir string) error {
	return RunWindowsServiceForSpec(ServiceSpec{
		Name:     ServiceName,
		WorkDir:  cpaDir,
		ExecPath: filepath.Join(cpaDir, CPABinaryNameForOS("windows")),
		ExecArgs: []string{"-config", filepath.Join(cpaDir, "config.yaml")},
		LogDir:   filepath.Join(cpaDir, "logs"),
		LogFile:  filepath.Join(cpaDir, "logs", "cpa.log"),
	})
}

// RunWindowsServiceForSpec hosts any child process cleanly under Windows SCM.
func RunWindowsServiceForSpec(spec ServiceSpec) error {
	return svc.Run(spec.Name, &winServiceHandler{spec: spec})
}

type winServiceHandler struct {
	spec ServiceSpec
}

func (h *winServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending}

	_ = os.MkdirAll(h.spec.LogDir, 0o755)
	logFile, _ := os.OpenFile(h.spec.logFilePath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logFile != nil {
		defer logFile.Close()
	}

	cmd := exec.Command(h.spec.ExecPath, h.spec.ExecArgs...)
	cmd.Dir = h.spec.WorkDir
	if envList := h.spec.sortedEnvList(); len(envList) > 0 {
		cmd.Env = append(os.Environ(), envList...)
	}
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	if err := cmd.Start(); err != nil {
		return true, 1
	}

	childDone := make(chan error, 1)
	go func() {
		childDone <- cmd.Wait()
	}()

	status <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case <-childDone:
			status <- svc.Status{State: svc.StopPending}
			return false, 0
		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				select {
				case <-childDone:
				case <-time.After(5 * time.Second):
				}
				return false, 0
			}
		}
	}
}

type windowsUserTaskServiceManager struct {
	spec ServiceSpec
}

func (u *windowsUserTaskServiceManager) Backend() string {
	return "windows-task"
}

func (u *windowsUserTaskServiceManager) Install(ctx context.Context) error {
	if err := os.MkdirAll(u.spec.LogDir, 0o755); err != nil {
		return err
	}
	tr := buildWindowsCmdLine(u.spec.ExecPath, u.spec.ExecArgs)
	_, _ = runCommand(ctx, "schtasks", "/Create", "/F", "/SC", "ONLOGON", "/TN", u.spec.Name, "/TR", tr)
	return os.WriteFile(u.spec.markerFilePath(), []byte("name="+u.spec.Name+"\n"), 0o600)
}

func (u *windowsUserTaskServiceManager) Uninstall(ctx context.Context) error {
	_ = u.Stop(ctx)
	_, _ = runCommand(ctx, "schtasks", "/Delete", "/TN", u.spec.Name, "/F")
	_ = os.Remove(u.spec.markerFilePath())
	return nil
}

func (u *windowsUserTaskServiceManager) Start(_ context.Context) error {
	if st, err := u.Status(context.Background()); err == nil && st.Running {
		return nil
	}
	if err := os.MkdirAll(u.spec.LogDir, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(u.spec.logFilePath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(u.spec.ExecPath, u.spec.ExecArgs...)
	cmd.Dir = u.spec.WorkDir
	if envList := u.spec.sortedEnvList(); len(envList) > 0 {
		cmd.Env = append(os.Environ(), envList...)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	const detachedProcess = 0x00000008
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	_ = logFile.Close()
	return writePIDFile(u.spec.pidFilePath(), pid)
}

func (u *windowsUserTaskServiceManager) Stop(ctx context.Context) error {
	pid, err := readPIDFile(u.spec.pidFilePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		_ = os.Remove(u.spec.pidFilePath())
		return nil
	}
	_, _ = runCommand(ctx, "taskkill", "/PID", fmt.Sprintf("%d", pid), "/T", "/F")
	_ = os.Remove(u.spec.pidFilePath())
	return nil
}

func (u *windowsUserTaskServiceManager) Restart(ctx context.Context) error {
	if err := u.Stop(ctx); err != nil {
		return err
	}
	return u.Start(ctx)
}

func (u *windowsUserTaskServiceManager) Status(ctx context.Context) (ServiceStatus, error) {
	_, markerErr := os.Stat(u.spec.markerFilePath())
	st := ServiceStatus{
		Installed: markerErr == nil,
		Detail:    "Windows User Task (" + u.spec.pidFilePath() + ")",
	}
	if _, err := runCommand(ctx, "schtasks", "/Query", "/TN", u.spec.Name); err == nil {
		st.Enabled = true
		st.Installed = true
	}
	if pid, err := readPIDFile(u.spec.pidFilePath()); err == nil {
		if out, err := runCommand(ctx, "tasklist", "/FI", fmt.Sprintf("PID eq %d", pid)); err == nil && strings.Contains(out, fmt.Sprintf("%d", pid)) {
			st.Running = true
			st.PID = pid
			st.Installed = true
		}
	}
	return st, nil
}
