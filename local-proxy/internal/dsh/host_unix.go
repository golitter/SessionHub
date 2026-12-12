//go:build !windows

package dsh

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

func hostCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	// Give DSH a chance to flush its log and release the writer.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	return cmd
}

func trackHost(context.Context, *os.Process) (func(), error) { return func() {}, nil }
