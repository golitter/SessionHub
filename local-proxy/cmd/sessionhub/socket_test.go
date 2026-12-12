//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSharedCodexChecksConnectionBeforeServe(t *testing.T) {
	isolateProjectConfig(t)
	t.Setenv("SESSIONHUB_MAIL_CONFIG", "off")
	dir, err := os.MkdirTemp("", "sh-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "stale.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if errors.Is(err, os.ErrPermission) || os.IsPermission(err) {
		t.Skipf("Unix sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var out bytes.Buffer
	err = run(ctx, []string{"serve", "-listen", "127.0.0.1:0", "-codex-socket", path}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "-codex-socket") || strings.Contains(out.String(), "listening") {
		t.Errorf("expected startup rejection before printing a URL, got %v", err)
	}
}
