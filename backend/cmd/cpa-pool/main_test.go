package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRunHelpListsOperationalSubcommands(t *testing.T) {
	var output bytes.Buffer
	if err := run(context.Background(), []string{"--help"}, &output); err != nil {
		t.Fatalf("run help failed: %v", err)
	}
	text := output.String()
	for _, want := range []string{
		"cpa-pool",
		"install service",
		"uninstall service",
		"start",
		"restart",
		"stop",
		"update -v",
		"update lts",
		"cpa",
		"migrate",
		"serve",
		"doctor",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("help output missing %q: %s", want, text)
		}
	}
}

func TestRunHelpFollowsSystemLocale(t *testing.T) {
	t.Setenv("CPA_POOL_LANG", "en_US.UTF-8")
	var outEN bytes.Buffer
	if err := run(context.Background(), []string{"--help"}, &outEN); err != nil {
		t.Fatalf("EN help failed: %v", err)
	}
	if !strings.Contains(outEN.String(), "Service & Update (cpa-pool):") {
		t.Fatalf("expected English usage, got:\n%s", outEN.String())
	}

	t.Setenv("CPA_POOL_LANG", "zh_CN.UTF-8")
	var outZH bytes.Buffer
	if err := run(context.Background(), []string{"--help"}, &outZH); err != nil {
		t.Fatalf("ZH help failed: %v", err)
	}
	if !strings.Contains(outZH.String(), "服务与更新 (cpa-pool):") {
		t.Fatalf("expected Chinese usage, got:\n%s", outZH.String())
	}
}

func TestRunVersionFlag(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-v"}, &out); err != nil {
		t.Fatalf("run -v failed: %v", err)
	}
	text := strings.TrimSpace(out.String())
	if !strings.HasPrefix(text, "cpa-pool v") {
		t.Fatalf("unexpected -v output: %q", text)
	}
}

func TestBackendAddrRejectsBarePort(t *testing.T) {
	t.Setenv("CPA_POOL_ADDR", "18317")
	if _, err := backendAddr(); err == nil {
		t.Fatal("backendAddr accepted a bare port")
	}
}

func TestBackendAddrFallsBackToLegacyEnv(t *testing.T) {
	t.Setenv("CPA_POOL_ADDR", "")
	t.Setenv("CPA_HELPER_NEXT_ADDR", "")
	t.Setenv("CPA_HELPER_ADDR", "127.0.0.1:18319")
	got, err := backendAddr()
	if err != nil {
		t.Fatalf("backendAddr failed: %v", err)
	}
	if got != "127.0.0.1:18319" {
		t.Fatalf("backendAddr = %q, want 127.0.0.1:18319", got)
	}
}
