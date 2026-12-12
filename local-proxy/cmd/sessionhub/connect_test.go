package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
	"sessionhub/local-proxy/internal/relay"
	"sessionhub/local-proxy/internal/session"
)

const testProxyToken = "0123456789abcdef0123456789abcdef"

func TestServeValidatesServerBeforeHostStartup(t *testing.T) {
	isolateProjectConfig(t)
	localToken := strings.Repeat("L", 32)
	t.Setenv("SESSIONHUB_TOKEN", localToken)
	missing := filepath.Join(t.TempDir(), "missing.exe")
	const local = "ws://127.0.0.1:3220"
	for _, tc := range []struct {
		args  []string
		token string
		want  string
	}{
		{[]string{"-proxy-id", "box"}, testProxyToken, "-server"},
		{[]string{"-server", local}, testProxyToken, "-proxy-id"},
		{[]string{"-server=", "-proxy-id="}, testProxyToken, "-server"},
		{[]string{"-server", local, "-proxy-id", "../bad"}, testProxyToken, "-proxy-id"},
		{[]string{"-server", local, "-proxy-id", "box"}, "", "SESSIONHUB_PROXY_TOKEN"},
		{[]string{"-server", local, "-proxy-id", "box"}, testProxyToken[:31], "SESSIONHUB_PROXY_TOKEN"},
		{[]string{"-server", local, "-proxy-id", "box"}, testProxyToken + " ", "SESSIONHUB_PROXY_TOKEN"},
		{[]string{"-server", local, "-proxy-id", "box"}, testProxyToken + "汉", "SESSIONHUB_PROXY_TOKEN"},
		{[]string{"-server", local, "-proxy-id", "box"}, localToken, "SESSIONHUB_PROXY_TOKEN"},
		{[]string{"-server", local, "-proxy-id", "box"}, testProxyToken, ""},
		{[]string{"-server", "ws://[::1]:3220/", "-proxy-id", "box"}, testProxyToken, ""},
		{[]string{"-server", "wss://example.test/gateway/", "-proxy-id", "box"}, testProxyToken, ""},
	} {
		t.Setenv("SESSIONHUB_PROXY_TOKEN", tc.token)
		base := []string{"serve", "-agent", "dsh", "-dsh", missing}
		err := run(context.Background(), append(base, tc.args...), io.Discard, io.Discard)
		var lookup *exec.Error
		if tc.want == "" {
			if !errors.As(err, &lookup) || lookup.Name != missing {
				t.Errorf("valid %q should reach Host launch, got %v", tc.args, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "not defined") || tc.token != "" && strings.Contains(err.Error(), tc.token) {
			t.Errorf("%q should fail on %s before starting the Host, got %v", tc.args, tc.want, err)
		}
	}
	t.Setenv("SESSIONHUB_PROXY_TOKEN", testProxyToken)
	for _, server := range []string{
		"http://127.0.0.1", "ws://example.test", "ws://192.168.1.2", "ws://0.0.0.0",
		"wss://", "wss://:3220", "ws://127.0.0.1:70000", "wss://user:private@example.test",
		"wss://example.test?q=private", "wss://example.test#private",
	} {
		err := run(context.Background(), []string{"serve", "-agent", "dsh", "-dsh", missing, "-server", server, "-proxy-id", "box"}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "-server") || strings.Contains(err.Error(), "not defined") || strings.Contains(err.Error(), "private") {
			t.Errorf("-server %q should be rejected without echoing private details, got %v", server, err)
		}
	}
}

func testRelayServer(t *testing.T) (string, <-chan *websocket.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skipf("loopback sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	peers := make(chan *websocket.Conn, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/gateway/api/v1/connect/desk/codex" || r.Header.Get("Authorization") != "Bearer "+testProxyToken || r.Header.Get("Cookie") != "" {
			t.Error("unexpected path or credentials in upgrade")
			http.Error(w, "bad upgrade", http.StatusForbidden)
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- conn
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return "ws://" + listener.Addr().String() + "/gateway/", peers
}

func TestServeConnectsAndRelaysProjects(t *testing.T) {
	isolateProjectConfig(t)
	url, peers := testRelayServer(t)
	t.Setenv("SESSIONHUB_PROXY_TOKEN", testProxyToken)
	t.Setenv("SESSIONHUB_TOKEN", "test-local")
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := []string{"serve", "-listen", "127.0.0.1:0", "-project", dir, "-codex", filepath.Join(dir, "missing"),
		"-server", url, "-proxy-id", "desk"}
	done := make(chan error, 1)
	var log bytes.Buffer
	go func() { done <- run(ctx, args, io.Discard, &log) }()
	var peer *websocket.Conn
	select {
	case peer = <-peers:
	case err := <-done:
		t.Fatalf("serve stopped before connecting: %v", err)
	case <-ctx.Done():
		t.Fatal("serve never connected")
	}
	defer peer.Close()
	peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	var pong string
	peer.SetPongHandler(func(data string) error { pong = data; return nil })
	if err := peer.WriteMessage(websocket.PingMessage, []byte("alive")); err != nil {
		t.Fatal(err)
	}
	if err := peer.WriteJSON(map[string]string{"type": "request", "id": "1", "method": "GET", "path": "/api/v1/projects"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"response", "chunk", "end"} {
		kind, data, err := peer.ReadMessage()
		var frame bridge.Frame
		if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &frame) != nil || frame.Type != want || frame.ID != "1" {
			t.Fatalf("expected %s text frame, got %q, %v", want, data, err)
		}
		if want == "response" && (frame.Status != 200 || frame.ContentType != "application/json") {
			t.Fatalf("unexpected response: %s", data)
		}
		if want == "chunk" && !bytes.Contains(frame.Data, []byte(`"name":"`+filepath.Base(dir)+`"`)) {
			t.Fatalf("missing configured project: %s", frame.Data)
		}
		if want == "chunk" {
			var choices struct {
				Assistants []struct {
					ID, Agent   string
					Independent bool
				}
			}
			if err := json.Unmarshal(frame.Data, &choices); err != nil || len(choices.Assistants) != 1 {
				t.Fatalf("missing independent assistant: %s", frame.Data)
			}
			if a := choices.Assistants[0]; a.ID != "independent" || a.Agent != "codex" || !a.Independent {
				t.Fatalf("unexpected assistant: %+v", a)
			}
		}
	}
	if pong != "alive" {
		t.Errorf("got pong %q", pong)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil || strings.Contains(log.String(), testProxyToken) {
			t.Fatalf("unexpected serve result or disclosed token: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown blocked on the WebSocket")
	}
	if _, _, err := peer.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Errorf("expected normal close, got %v", err)
	}
}

type heldTurn struct {
	session.Adapter
	release chan struct{}
}

func (a heldTurn) SendSessionMessage(ctx context.Context, id, text string, emit func(session.Event) error) error {
	if text == "remote" {
		if err := emit(session.Event{Type: "turn.accepted", SessionID: id}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.release:
		}
	}
	return emit(session.Event{Type: "turn.finished", SessionID: id, Terminal: true})
}

func TestServeSharesSessionWriterAcrossTransports(t *testing.T) {
	url, peers := testRelayServer(t)
	client, err := relay.New(url, "desk", "codex", testProxyToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSIONHUB_TOKEN", "direct")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	reader, writer := io.Pipe()
	adapter := heldTurn{release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		defer writer.Close()
		done <- serve(ctx, adapter, serveConfig{listen: "127.0.0.1:0", relay: client}, writer, nil)
	}()
	defer func() {
		cancel()
		reader.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimPrefix(strings.TrimSpace(line), "SessionHub listening at ")
	const path = "/api/v1/sessions/a%2Fb/messages"
	direct := func(token string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", base+path, strings.NewReader(`{"text":"direct"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("direct request got %d, want %d", res.StatusCode, want)
		}
	}
	var peer *websocket.Conn
	select {
	case peer = <-peers:
	case <-ctx.Done():
		t.Fatal("serve never connected")
	}
	defer peer.Close()
	peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := peer.WriteJSON(bridge.Frame{Type: "request", ID: "send", Method: "POST", Path: path, Data: []byte(`{"text":"remote"}`)}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"response", "chunk", "chunk", "end"} {
		var f bridge.Frame
		if err := peer.ReadJSON(&f); err != nil || f.Type != want || f.ID != "send" {
			t.Fatalf("expected %s, got %+v %v", want, f, err)
		}
		if f.Type == "response" && (f.Status != 200 || f.ContentType != "application/x-ndjson") {
			t.Fatalf("bad stream: %+v", f)
		}
		if bytes.Contains(f.Data, []byte("turn.accepted")) {
			direct(testProxyToken, http.StatusUnauthorized)
			direct("direct", http.StatusConflict)
			close(adapter.release)
		}
	}
	direct("direct", http.StatusOK)
}
