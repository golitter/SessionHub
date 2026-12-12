package dsh

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Re-enter this Windows binary through a batch shim, as npm would launch Node.
// The child deliberately keeps the output pipe open until the job is closed.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--profile" {
		if strings.Join(os.Args[1:], " ") != "--profile web --no-open --host 127.0.0.1 --port 0" || os.Getenv("SESSIONHUB_TOKEN") != "" {
			os.Exit(2)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(3)
		}
		fmt.Printf("dsh web: http://%s/?test=once\n", listener.Addr())
		_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("test") != "once" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "ok", Path: "/"})
			http.Redirect(w, r, "/", http.StatusSeeOther)
		}))
		os.Exit(4)
	}
	os.Exit(m.Run())
}

func TestWindowsShimStopsWithProxy(t *testing.T) {
	t.Setenv("SESSIONHUB_TOKEN", "not-for-child")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_TEST_EXE", exe)
	launcher := filepath.Join(t.TempDir(), "中文 & spaces.cmd")
	if err := os.WriteFile(launcher, []byte("@echo off\r\n\"%DSH_TEST_EXE%\" %*\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	host, err := Start(ctx, launcher)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	host.Close()
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("child kept the proxy waiting on inherited output after shutdown: %s", elapsed)
	}
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(host.baseURL, "http://"), time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("DSH launcher left its child listening after Close")
	}
}
