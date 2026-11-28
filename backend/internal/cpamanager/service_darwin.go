//go:build darwin

package cpamanager

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var launchdPIDPattern = regexp.MustCompile(`(?m)^\s*pid\s*=\s*(\d+)`)

func newPlatformServiceManager(spec ServiceSpec) (ServiceManager, error) {
	return &launchdServiceManager{
		spec:       spec,
		systemWide: os.Geteuid() == 0,
	}, nil
}

type launchdServiceManager struct {
	spec       ServiceSpec
	systemWide bool
}

func (l *launchdServiceManager) Backend() string {
	if l.systemWide {
		return "launchd-daemon"
	}
	return "launchd-agent"
}

func (l *launchdServiceManager) label() string {
	return l.spec.launchdLabel()
}

func (l *launchdServiceManager) plistPath() (string, error) {
	if l.systemWide {
		return filepath.Join("/Library/LaunchDaemons", l.label()+".plist"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", l.label()+".plist"), nil
}

func (l *launchdServiceManager) domainTarget() string {
	if l.systemWide {
		return "system"
	}
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func (l *launchdServiceManager) serviceTarget() string {
	return l.domainTarget() + "/" + l.label()
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func (l *launchdServiceManager) renderPlist() string {
	stdoutLog := filepath.Join(l.spec.LogDir, l.spec.Name+".stdout.log")
	stderrLog := filepath.Join(l.spec.LogDir, l.spec.Name+".stderr.log")

	var progArgs strings.Builder
	fmt.Fprintf(&progArgs, "    <string>%s</string>\n", xmlEscape(l.spec.ExecPath))
	for _, arg := range l.spec.ExecArgs {
		fmt.Fprintf(&progArgs, "    <string>%s</string>\n", xmlEscape(arg))
	}

	var envSection strings.Builder
	if envList := l.spec.sortedEnvList(); len(envList) > 0 {
		envSection.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, kv := range envList {
			k, v, _ := strings.Cut(kv, "=")
			fmt.Fprintf(&envSection, "    <key>%s</key>\n    <string>%s</string>\n", xmlEscape(k), xmlEscape(v))
		}
		envSection.WriteString("  </dict>\n")
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>WorkingDirectory</key>
  <string>%s</string>
%s  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`,
		xmlEscape(l.label()),
		progArgs.String(),
		xmlEscape(l.spec.WorkDir),
		envSection.String(),
		xmlEscape(stdoutLog),
		xmlEscape(stderrLog),
	)
}

func (l *launchdServiceManager) Install(ctx context.Context) error {
	plistPath, err := l.plistPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(l.spec.LogDir, 0o755); err != nil {
		return err
	}
	_, _ = runCommand(ctx, "launchctl", "bootout", l.serviceTarget())
	if err := os.WriteFile(plistPath, []byte(l.renderPlist()), 0o644); err != nil {
		return fmt.Errorf("write launchd plist %s: %w", plistPath, err)
	}
	return nil
}

func (l *launchdServiceManager) Uninstall(ctx context.Context) error {
	plistPath, err := l.plistPath()
	if err != nil {
		return err
	}
	_ = l.Stop(ctx)
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove launchd plist %s: %w", plistPath, err)
	}
	return nil
}

func (l *launchdServiceManager) Start(ctx context.Context) error {
	plistPath, err := l.plistPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(plistPath); err != nil {
		return fmt.Errorf("launchd plist not found (%s); install service first", plistPath)
	}
	if _, printErr := runCommand(ctx, "launchctl", "print", l.serviceTarget()); printErr == nil {
		if out, err := runCommand(ctx, "launchctl", "kickstart", "-k", l.serviceTarget()); err != nil {
			return fmt.Errorf("launchctl kickstart: %w (%s)", err, out)
		}
		return nil
	}
	if out, err := runCommand(ctx, "launchctl", "bootstrap", l.domainTarget(), plistPath); err != nil {
		if loadOut, loadErr := runCommand(ctx, "launchctl", "load", "-w", plistPath); loadErr != nil {
			return fmt.Errorf("launchctl bootstrap failed: %w (%s); fallback load failed: %v (%s)", err, out, loadErr, loadOut)
		}
	}
	return nil
}

func (l *launchdServiceManager) Stop(ctx context.Context) error {
	plistPath, err := l.plistPath()
	if err != nil {
		return err
	}
	if out, err := runCommand(ctx, "launchctl", "bootout", l.serviceTarget()); err != nil {
		if _, unloadErr := runCommand(ctx, "launchctl", "unload", "-w", plistPath); unloadErr != nil {
			if strings.Contains(out, "Could not find service") || strings.Contains(out, "No such process") {
				return nil
			}
			return fmt.Errorf("launchctl bootout: %w (%s)", err, out)
		}
	}
	return nil
}

func (l *launchdServiceManager) Restart(ctx context.Context) error {
	if _, printErr := runCommand(ctx, "launchctl", "print", l.serviceTarget()); printErr == nil {
		if _, err := runCommand(ctx, "launchctl", "kickstart", "-k", l.serviceTarget()); err == nil {
			return nil
		}
	}
	if err := l.Stop(ctx); err != nil {
		return err
	}
	return l.Start(ctx)
}

func (l *launchdServiceManager) Status(ctx context.Context) (ServiceStatus, error) {
	plistPath, err := l.plistPath()
	if err != nil {
		return ServiceStatus{}, err
	}
	_, statErr := os.Stat(plistPath)
	st := ServiceStatus{
		Installed: statErr == nil,
		Enabled:   statErr == nil,
		Detail:    plistPath,
	}
	if !st.Installed {
		return st, nil
	}
	out, err := runCommand(ctx, "launchctl", "print", l.serviceTarget())
	if err == nil {
		if strings.Contains(out, "state = running") {
			st.Running = true
		}
		if matches := launchdPIDPattern.FindStringSubmatch(out); len(matches) >= 2 {
			if pid, pErr := strconv.Atoi(matches[1]); pErr == nil && pid > 0 {
				st.PID = pid
				st.Running = true
			}
		}
	}
	return st, nil
}
