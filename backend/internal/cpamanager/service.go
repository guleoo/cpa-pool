package cpamanager

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type ServiceSpec struct {
	Name        string
	Label       string // macOS launchd label, e.g. com.cpapool.cpa or com.cpapool.server
	DisplayName string
	Description string
	WorkDir     string
	ExecPath    string
	ExecArgs    []string
	Env         map[string]string
	LogDir      string
	PIDFile     string
	LogFile     string
	WrapperExe  string
	WrapperArgs []string
}

type ServiceStatus struct {
	Installed bool
	Enabled   bool
	Running   bool
	PID       int
	Detail    string
}

type ServiceManager interface {
	Backend() string
	Install(ctx context.Context) error
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	Status(ctx context.Context) (ServiceStatus, error)
}

func (s ServiceSpec) pidFilePath() string {
	if strings.TrimSpace(s.PIDFile) != "" {
		return s.PIDFile
	}
	return filepath.Join(s.WorkDir, s.Name+".pid")
}

func (s ServiceSpec) logFilePath() string {
	if strings.TrimSpace(s.LogFile) != "" {
		return s.LogFile
	}
	return filepath.Join(s.LogDir, s.Name+".log")
}

func (s ServiceSpec) markerFilePath() string {
	return filepath.Join(s.WorkDir, "."+s.Name+".service")
}

func (s ServiceSpec) launchdLabel() string {
	if strings.TrimSpace(s.Label) != "" {
		return s.Label
	}
	return "com.cpapool." + strings.ReplaceAll(s.Name, " ", "-")
}

func (s ServiceSpec) sortedEnvList() []string {
	if len(s.Env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+s.Env[k])
	}
	return out
}

func readPIDFile(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pid in %s", path)
	}
	return pid, nil
}

func writePIDFile(path string, pid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600)
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}
