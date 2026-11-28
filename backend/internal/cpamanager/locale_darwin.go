//go:build darwin

package cpamanager

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func detectPlatformLocale() string {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleLocale").Output(); err == nil {
		if loc := strings.TrimSpace(string(out)); loc != "" {
			return loc
		}
	}
	if out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			trimmed := strings.Trim(strings.TrimSpace(line), `",() `)
			if trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}
