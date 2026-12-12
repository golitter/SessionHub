package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Acting as the DSH executable, accept startup and exit on the first RPC.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--profile" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(2)
		}
		fmt.Printf("dsh web: http://%s/?fixture=1\n", listener.Addr())
		_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/session/list" {
				os.Exit(12)
			}
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "ok", Path: "/"})
			w.WriteHeader(http.StatusSeeOther)
		}))
		os.Exit(3)
	}
	os.Exit(m.Run())
}

func TestServeHostLifecycle(t *testing.T) {
	// Detect environments which prohibit even local listeners before starting
	// a child whose startup output is intentionally suppressed by the proxy.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skipf("loopback sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSIONHUB_TOKEN", "sessionhub-test")
	for _, mode := range []string{"host exit", "normal shutdown"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			reader, writer := io.Pipe()
			defer reader.Close()
			done := make(chan error, 1)
			go func() {
				defer writer.Close()
				done <- run(ctx, []string{"serve", "-listen", "127.0.0.1:0", "-agent", "dsh", "-dsh", exe}, io.Discard, writer)
			}()
			line, err := bufio.NewReader(reader).ReadString('\n')
			if err != nil {
				t.Fatalf("proxy startup failed: %v", <-done)
			}
			address := strings.TrimPrefix(strings.TrimSpace(line), "SessionHub listening at http://")
			if mode == "host exit" {
				req, err := http.NewRequestWithContext(ctx, "GET", "http://"+address+"/api/v1/sessions", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer sessionhub-test")
				if res, err := http.DefaultClient.Do(req); err == nil {
					res.Body.Close()
				}
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if mode == "host exit" && (err == nil || !strings.Contains(err.Error(), "DSH Web Host exited")) {
					t.Fatalf("host exit was not reported: %v", err)
				}
				if mode == "normal shutdown" && err != nil {
					t.Fatalf("shutdown returned an error: %v", err)
				}
			case <-time.After(5 * time.Second):
				cancel()
				<-done
				t.Fatal("proxy kept listening after its Host stopped")
			}
			if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
				conn.Close()
				t.Fatal("proxy did not release its listening address")
			}
		})
	}
}
