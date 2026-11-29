package cpamanager

import (
	"os"
	"path/filepath"
	"testing"
)

func clearPoolEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"CPA_POOL_ADDR", "CPA_HELPER_NEXT_ADDR", "CPA_HELPER_ADDR",
		"CPA_POOL_DATA_DIR", "CPA_HELPER_NEXT_DATA_DIR", "CPA_HELPER_DATA_DIR",
	} {
		t.Setenv(name, "") // restores the original value after the test
	}
}

func TestCPACLIInheritsPoolServiceEnv(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{ExecPath: filepath.Join(dir, "cpa-pool")}
	if err := m.savePoolState(PoolServiceState{Addr: "0.0.0.0:4662", DataDir: "data"}); err != nil {
		t.Fatal(err)
	}

	t.Run("unset variables come from the service state", func(t *testing.T) {
		clearPoolEnv(t)
		m.inheritPoolServiceEnv()
		if got := os.Getenv("CPA_POOL_ADDR"); got != "0.0.0.0:4662" {
			t.Fatalf("CPA_POOL_ADDR = %q", got)
		}
		if got, want := os.Getenv("CPA_POOL_DATA_DIR"), filepath.Join(dir, "data"); got != want {
			t.Fatalf("CPA_POOL_DATA_DIR = %q, want %q", got, want)
		}
	})

	t.Run("explicit variables win", func(t *testing.T) {
		clearPoolEnv(t)
		t.Setenv("CPA_POOL_ADDR", "127.0.0.1:9999")
		t.Setenv("CPA_HELPER_DATA_DIR", "/srv/legacy")
		m.inheritPoolServiceEnv()
		if got := os.Getenv("CPA_POOL_ADDR"); got != "127.0.0.1:9999" {
			t.Fatalf("CPA_POOL_ADDR = %q", got)
		}
		if got := os.Getenv("CPA_POOL_DATA_DIR"); got != "" {
			t.Fatalf("CPA_POOL_DATA_DIR = %q, want unset (legacy variable set)", got)
		}
	})

	t.Run("no service state leaves the environment alone", func(t *testing.T) {
		clearPoolEnv(t)
		other := &Manager{ExecPath: filepath.Join(t.TempDir(), "cpa-pool")}
		other.inheritPoolServiceEnv()
		if os.Getenv("CPA_POOL_ADDR") != "" || os.Getenv("CPA_POOL_DATA_DIR") != "" {
			t.Fatal("environment changed without a service state")
		}
	})
}
