package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// Acting as the DSH executable, accept startup and exit on the first RPC.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "+me" || os.Args[1] == "message") && os.Getenv("SESSIONHUB_TEST_AGENTLY") != "" {
		os.Exit(fakeAgently())
	}
	if len(os.Args) > 1 && os.Args[1] == "--profile" {
		for _, key := range []string{"SESSIONHUB_TOKEN", "SESSIONHUB_PROXY_TOKEN", "SESSIONHUB_MAIL_CONFIG"} {
			if _, present := os.LookupEnv(key); present {
				os.Exit(4)
			}
		}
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
	// Local tests never send startup notifications through a user's configuration.
	os.Setenv("SESSIONHUB_MAIL_CONFIG", "off")
	os.Exit(m.Run())
}

func TestServeHostLifecycle(t *testing.T) {
	isolateProjectConfig(t)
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
	t.Setenv("SESSIONHUB_PROXY_TOKEN", testProxyToken)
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

type exitingHost struct {
	session.Adapter
	exit     chan error
	canceled chan bool
}

func (h exitingHost) ListSessions(ctx context.Context, _ string, _ session.PageOptions) (session.SessionPage, error) {
	h.exit <- errors.New("host stopped")
	select {
	case <-ctx.Done():
		h.canceled <- true
	case <-time.After(2 * time.Second):
		h.canceled <- false
	}
	return session.SessionPage{}, errors.New("host unavailable")
}

func TestHostExitCancelsOutstandingRequest(t *testing.T) {
	t.Setenv("SESSIONHUB_TOKEN", "sessionhub-test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	host := exitingHost{exit: make(chan error, 1), canceled: make(chan bool, 1)}
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- serve(ctx, host, serveConfig{listen: "127.0.0.1:0"}, writer, host.exit)
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		err = <-done
		if errors.Is(err, os.ErrPermission) {
			t.Skipf("loopback sockets unavailable: %v", err)
		}
		t.Fatalf("startup failed: %v", err)
	}
	base := strings.TrimPrefix(strings.TrimSpace(line), "SessionHub listening at ")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/sessions", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sessionhub-test")
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "DSH Web Host exited") {
		t.Fatalf("host exit was not reported: %v", err)
	}
	if !<-host.canceled {
		t.Fatal("in-flight request was not canceled on host exit")
	}
}

func TestServeSecondAddressSharesPortAndToken(t *testing.T) {
	// Stand in for the LAN interface with a second loopback address. The
	// default suite must never expose a test proxy to the network.
	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	probe.Close()
	t.Setenv("SESSIONHUB_TOKEN", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- serve(ctx, nil, serveConfig{listen: "127.0.0.1:0", lanIP: "::1"}, writer, nil)
	}()
	var urls []string
	var token string
	lines := bufio.NewScanner(reader)
	for lines.Scan() {
		line := lines.Text()
		if _, address, ok := strings.Cut(line, "http://"); ok {
			urls = append(urls, address)
		}
		if value, ok := strings.CutPrefix(line, "SessionHub bearer token: "); ok {
			token = value
			break
		}
	}
	if len(urls) != 2 || token == "" {
		t.Fatalf("expected two listeners and a generated token, got %v", urls)
	}
	_, port, err := net.SplitHostPort(urls[0])
	if err != nil || urls[0] != "127.0.0.1:"+port || urls[1] != "[::1]:"+port {
		t.Fatalf("listeners must share the assigned port, got %v", urls)
	}
	for _, address := range urls {
		for _, tc := range []struct {
			path, key string
			status    int
		}{
			{"/", "", http.StatusOK},
			{"/api/v1/sessions", "", http.StatusUnauthorized},
			{"/api/v1/sessions", "wrong", http.StatusUnauthorized},
			{"/api/v1/sessions?limit=0", token, http.StatusBadRequest},
		} {
			req, err := http.NewRequestWithContext(ctx, "GET", "http://"+address+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.key != "" {
				req.Header.Set("Authorization", "Bearer "+tc.key)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != tc.status {
				t.Errorf("%s%s: got %d, want %d", address, tc.path, res.StatusCode, tc.status)
			}
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, address := range urls {
		if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			conn.Close()
			t.Errorf("still listening on %s", address)
		}
	}
}

func TestServeSecondBindFailureReleasesLoopback(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skipf("loopback sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	address := probe.Addr().String()
	probe.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// Cause the second bind to collide with the first.
	if err := serve(ctx, nil, serveConfig{listen: address, lanIP: "127.0.0.1"}, io.Discard, nil); err == nil {
		t.Fatal("proxy started after a failed second bind")
	}
	retry, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	retry.Close()
}

func TestLANChecksPeerAddress(t *testing.T) {
	handler := privateClients(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for addr, status := range map[string]int{
		"127.0.0.1:1200":            http.StatusNoContent,
		"[::1]:1200":                http.StatusNoContent,
		"10.0.1.2:1200":             http.StatusNoContent,
		"[::ffff:192.168.1.2]:1200": http.StatusNoContent,
		"[fd00::1]:1200":            http.StatusNoContent,
		"203.0.113.5:1200":          http.StatusForbidden,
		"[2001:db8::1]:1200":        http.StatusForbidden,
		"":                          http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = addr
		req.Header.Set("X-Forwarded-For", "192.168.1.2")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Errorf("%q got %d, want %d", addr, rec.Code, status)
		}
	}
}
