package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSHSelection(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "未安装 DSH", "dsh.exe")
	for _, args := range [][]string{
		{"list", "-agent", "dsh", "-dsh", missing},
		{"history", "-agent", "dsh", "-dsh", missing, "session-a"},
		{"send", "-agent", "dsh", "-dsh", missing, "-request-id", "retry-1", "session-a", "追问"},
		{"serve", "-agent", "dsh", "-dsh", missing},
	} {
		var out bytes.Buffer
		err := run(context.Background(), args, &out, &out)
		var lookup *exec.Error
		if !errors.As(err, &lookup) || lookup.Name != missing {
			t.Errorf("%v should use the selected DSH executable, got %v", args, err)
		}
	}
}

func TestInvalidAgentOptionsFailBeforeStartingChild(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{
		{"list", "-agent", "unknown"},
		{"history", "-agent", "dsh", "-codex", "codex.exe", "a"},
		{"list", "-dsh", "dsh.exe"},
		{"send", "-request-id", "cannot-retry-codex", "a", "test"},
		{"send", "-agent", "dsh", "-request-id", " ", "a", "test"},
	} {
		var out bytes.Buffer
		if err := run(context.Background(), args, &out, &out); err == nil || strings.Contains(err.Error(), "find ") || strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("expected invalid option for %v, got %v", args, err)
		}
	}
}

func TestNonLoopbackAddressRejectedBeforeDSHLaunch(t *testing.T) {
	var output bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.exe")
	err := run(context.Background(), []string{"serve", "-agent", "dsh", "-dsh", missing, "-listen", "0.0.0.0:3210"}, &output, &output)
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("expected address validation before launching the Host, got %v", err)
	}
}
