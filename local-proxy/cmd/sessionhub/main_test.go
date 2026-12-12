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

func TestServeRequiresConfiguredDirectoriesBeforeDSHLaunch(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	missing := filepath.Join(first, "missing.exe")
	for _, dirs := range [][]string{{""}, {missing}, {"main.go"}, {first, first + string(filepath.Separator)}, {first, second}} {
		var output bytes.Buffer
		args := []string{"serve", "-agent", "dsh", "-dsh", missing}
		for _, dir := range dirs {
			args = append(args, "-project", dir)
		}
		err := run(context.Background(), args, &output, &output)
		var lookup *exec.Error
		if dirs[len(dirs)-1] == second {
			if !errors.As(err, &lookup) || lookup.Name != missing {
				t.Errorf("valid projects should reach DSH startup, got %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "-project") || strings.Contains(err.Error(), "not defined") {
			t.Errorf("expected invalid project %v to fail before opening a Host, got %v", dirs, err)
		}
	}
}

func TestSharedCodexOptionRejectsAmbiguousTargets(t *testing.T) {
	isolateProjectConfig(t)
	fake := filepath.Join(t.TempDir(), "missing.sock")
	for _, args := range [][]string{
		{"-codex-socket", ""}, {"-codex-socket", "relative/path"},
		{"-codex-socket", fake}, {"-codex-socket", fake, "-codex-socket", fake},
		{"-codex-socket", fake, "-codex", "elsewhere"},
		{"-codex-socket", fake, "-agent", "dsh"},
	} {
		var out bytes.Buffer
		err := run(context.Background(), append([]string{"serve"}, args...), &out, &out)
		if err == nil || !strings.Contains(err.Error(), "-codex-socket") || strings.Contains(err.Error(), "not defined") || strings.Contains(out.String(), "listening") {
			t.Errorf("expected -codex-socket validation for %q before serving, got %v", args, err)
		}
	}
}

func TestDSHSelection(t *testing.T) {
	isolateProjectConfig(t)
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
	missing := filepath.Join(t.TempDir(), "missing.exe")
	for _, addr := range []string{"0.0.0.0:3210", "[::]:3210", "192.168.1.5:3210", "host:3210"} {
		var output bytes.Buffer
		err := run(context.Background(), []string{"serve", "-agent", "dsh", "-dsh", missing, "-listen", addr}, &output, &output)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("expected -listen %s to fail before launching the Host, got %v", addr, err)
		}
	}
}

func TestLANRequiresExplicitPrivateIPBeforeDSHLaunch(t *testing.T) {
	isolateProjectConfig(t)
	missing := filepath.Join(t.TempDir(), "missing.exe")
	for _, addr := range []string{"", "0.0.0.0", "::", "127.0.0.1", "localhost", "203.0.113.1", "2001:db8::1", "192.168.1.5:3210"} {
		var output bytes.Buffer
		err := run(context.Background(), []string{"serve", "-agent", "dsh", "-dsh", missing, "-lan", addr}, &output, &output)
		if err == nil || !strings.Contains(err.Error(), "private IP") {
			t.Errorf("expected -lan %q to fail before launching the Host, got %v", addr, err)
		}
	}
	for _, addr := range []string{"10.0.0.1", "172.16.0.5", "192.168.1.5", "fd12::1"} {
		var output bytes.Buffer
		err := run(context.Background(), []string{"serve", "-agent", "dsh", "-dsh", missing, "-lan", addr}, &output, &output)
		var lookup *exec.Error
		if !errors.As(err, &lookup) || lookup.Name != missing {
			t.Errorf("expected -lan %q to reach Host startup, got %v", addr, err)
		}
	}
}
