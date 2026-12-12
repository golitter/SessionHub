package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

func startClient(t *testing.T, server, routes http.Handler) context.CancelFunc {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skipf("loopback sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: server}
	go s.Serve(listener)
	t.Cleanup(func() { s.Close() })
	client, err := New("ws://"+listener.Addr().String(), "desk", "dsh", strings.Repeat("R", 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.Run(ctx, routes)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("relay did not shut down")
		}
	})
	return cancel
}

func relayPeers(t *testing.T, routes http.HandlerFunc) func() *websocket.Conn {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	startClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/connect/desk/dsh" {
			t.Errorf("unexpected endpoint %q", r.URL.Path)
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- conn
	}), routes)
	return func() *websocket.Conn {
		t.Helper()
		select {
		case conn := <-peers:
			t.Cleanup(func() { conn.Close() })
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			return conn
		case <-time.After(5 * time.Second):
			t.Fatal("no connection")
			return nil
		}
	}
}

func send(t *testing.T, peer *websocket.Conn, f bridge.Frame) {
	t.Helper()
	if err := peer.WriteJSON(f); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, peer *websocket.Conn, id, kind string) bridge.Frame {
	t.Helper()
	var f bridge.Frame
	if err := peer.ReadJSON(&f); err != nil {
		t.Fatal(err)
	}
	if f.ID != id || f.Type != kind {
		t.Fatalf("expected %s/%s, got %s/%s", id, kind, f.ID, f.Type)
	}
	return f
}

func TestRelayRejectsNonBusinessRequests(t *testing.T) {
	peer := relayPeers(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request reached handler: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	})()
	for _, f := range []bridge.Frame{
		{Method: "GET", Path: "/web/"},
		{Method: "POST", Path: "/api/v1/browser-session"},
		{Method: "POST", Path: "/api/v1/mail-login"},
		{Method: "GET", Path: "http://localhost/api/v1/projects"},
		{Method: "DELETE", Path: "/api/v1/sessions"},
		{Method: "GET", Path: "/api/v1/sessions", Data: []byte("{}")},
		{Method: "GET", Path: "/api/v1/sessions?cwd=" + strings.Repeat("a", 64<<10)},
		{Method: "POST", Path: "/api/v1/sessions/x/messages", Data: make([]byte, 1<<20+1)},
	} {
		f.ID, f.Type = "reject", "request"
		send(t, peer, f)
		receive(t, peer, f.ID, "error")
	}
}

func TestCancelBeforeDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := connection{}
	c.handle(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("already canceled request reached the handler")
	}), bridge.Frame{Type: "request", ID: "one", Method: "POST", Path: "/api/v1/sessions/x/messages"})
}

func TestRelayLimitsHeadersAndChunks(t *testing.T) {
	data := bytes.Repeat([]byte("流式数据"), 12000)
	peer := relayPeers(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery == "panic" {
			panic("private diagnostic")
		}
		if r.URL.EscapedPath() != "/api/v1/sessions/a%2Fb/history" || r.URL.Query().Get("cursor") != "a b" || len(r.Header) != 0 {
			t.Error("request changed or included headers")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "private-cookie")
		w.WriteHeader(202)
		w.Write(data)
	})()
	send(t, peer, bridge.Frame{Type: "request", ID: "panic", Method: "GET", Path: "/api/v1/sessions?panic"})
	if f := receive(t, peer, "panic", "error"); len(f.Data) != 0 {
		t.Fatal("error disclosed details")
	}
	send(t, peer, bridge.Frame{Type: "request", ID: "get", Method: "GET", Path: "/api/v1/sessions/a%2Fb/history?cursor=a+b"})
	if f := receive(t, peer, "get", "response"); f.Status != 202 || f.ContentType != "application/json" {
		t.Fatalf("unexpected response: %+v", f)
	}
	var got []byte
	for len(got) < len(data) {
		f := receive(t, peer, "get", "chunk")
		if len(f.Data) == 0 || len(f.Data) > 64<<10 {
			t.Fatalf("chunk size %d", len(f.Data))
		}
		got = append(got, f.Data...)
	}
	receive(t, peer, "get", "end")
	if !bytes.Equal(data, got) {
		t.Fatal("body changed")
	}
}

func TestCancellationDisconnectAndReconnect(t *testing.T) {
	finished := make(chan string, 2)
	next := relayPeers(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"text":"继续"}` || len(r.Header) != 1 || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected body or headers")
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Write([]byte("accepted\n"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		if strings.Contains(r.URL.Path, "retry") {
			return
		}
		<-r.Context().Done()
		finished <- r.URL.Path
	})
	start := func(peer *websocket.Conn, id string) {
		t.Helper()
		send(t, peer, bridge.Frame{Type: "request", ID: id, Method: "POST", Path: "/api/v1/sessions/" + id + "/messages", Data: []byte(`{"text":"继续"}`)})
		if f := receive(t, peer, id, "response"); f.Status != 200 || f.ContentType != "application/x-ndjson" {
			t.Fatalf("bad streaming response: %+v", f)
		}
		if f := receive(t, peer, id, "chunk"); string(f.Data) != "accepted\n" {
			t.Fatalf("missing progress: %s", f.Data)
		}
	}
	await := func(id string) {
		t.Helper()
		select {
		case path := <-finished:
			if path != "/api/v1/sessions/"+id+"/messages" {
				t.Fatalf("wrong request canceled: %s", path)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("request %s still running", id)
		}
	}
	peer := next()
	start(peer, "one")
	start(peer, "two")
	send(t, peer, bridge.Frame{Type: "cancel", ID: "one"})
	await("one")
	start(peer, "retry")
	receive(t, peer, "retry", "end")
	disconnected := time.Now()
	peer.Close()
	await("two")
	peer = next()
	if time.Since(disconnected) < 500*time.Millisecond {
		t.Fatal("reconnected without backoff")
	}
	start(peer, "retry")
	receive(t, peer, "retry", "end")
}

func TestConcurrentRequestLimit(t *testing.T) {
	peer := relayPeers(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		<-r.Context().Done()
	})()
	for i := 0; i < 32; i++ {
		send(t, peer, bridge.Frame{Type: "request", ID: strconv.Itoa(i), Method: "GET", Path: "/api/v1/projects"})
	}
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		var f bridge.Frame
		if err := peer.ReadJSON(&f); err != nil || f.Type != "response" || seen[f.ID] {
			t.Fatalf("invalid concurrent response: %+v, %v", f, err)
		}
		seen[f.ID] = true
	}
	send(t, peer, bridge.Frame{Type: "request", ID: "extra", Method: "GET", Path: "/api/v1/projects"})
	receive(t, peer, "extra", "error")
}

func TestShutdownDuringUpgrade(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	cancel := startClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(canceled)
	}), nil)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing upgrade")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("pending handshake not interrupted")
	}
}
