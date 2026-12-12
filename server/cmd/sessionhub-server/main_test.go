package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupChecks(t *testing.T) {
	t.Setenv("SESSIONHUB_TOKEN", strings.Repeat("x", 32))
	for _, tc := range []struct {
		args   []string
		reason string
	}{
		{nil, "-config"},
		{[]string{"-config", "test", "-listen", ":3220"}, "TLS"},
		{[]string{"-config", "test", "-tls-cert", "file"}, "-tls-key"},
		{[]string{"-config", "test", "extra"}, "arguments"},
	} {
		if err := run(context.Background(), tc.args, io.Discard); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%v: %v", tc.args, err)
		}
	}
	t.Setenv("SESSIONHUB_TOKEN", "")
	if err := run(context.Background(), []string{"-config", "test"}, io.Discard); err == nil || !strings.Contains(err.Error(), "SESSIONHUB_TOKEN") {
		t.Fatal(err)
	}
}

func TestFailedStartupLeavesRegistryUntouched(t *testing.T) {
	t.Setenv("SESSIONHUB_TOKEN", strings.Repeat("b", 32))
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte(`{"proxies":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-listen", "127.0.0.1:bad-port"},
		{"-tls-cert", filepath.Join(dir, "missing"), "-tls-key", filepath.Join(dir, "missing")},
	} {
		err := run(context.Background(), append([]string{"-config", config}, args...), io.Discard)
		if err == nil {
			t.Fatal("expected startup failure")
		}
		if _, err := os.Stat(filepath.Join(dir, "sessionhub.db")); !os.IsNotExist(err) {
			t.Fatal("registry was touched before startup checks")
		}
	}
}
