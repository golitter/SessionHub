package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

const timeout = 3 * time.Second

type fixture struct {
	*Hub
	url string
}

func setup(t *testing.T, callback func(string, string) error) fixture {
	t.Helper()
	hub := New(callback)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if errors.Is(err, os.ErrPermission) {
		t.Skip("loopback unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.Connect(w, r, "box", strings.TrimPrefix(r.URL.Path, "/"))
	})}
	go server.Serve(l)
	t.Cleanup(func() {
		hub.Close()
		server.Close()
	})
	return fixture{hub, "ws://" + l.Addr().String() + "/"}
}

func (h fixture) await(t *testing.T, agent string, online bool) {
	t.Helper()
	end := time.Now().Add(timeout)
	for h.Online("box", agent) != online {
		if time.Now().After(end) {
			t.Fatalf("expected %s online=%v", agent, online)
		}
		time.Sleep(time.Millisecond)
	}
}

func (h fixture) dial(t *testing.T, agent string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(h.url+agent, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetReadDeadline(time.Now().Add(timeout))
	h.await(t, agent, true)
	return conn
}

func read(t *testing.T, c *websocket.Conn, kind string) bridge.Frame {
	t.Helper()
	var frame bridge.Frame
	if err := c.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	if frame.Type != kind || frame.ID == "" {
		t.Fatalf("unexpected %s frame %+v", kind, frame)
	}
	return frame
}

func write(t *testing.T, c *websocket.Conn, frames ...bridge.Frame) {
	t.Helper()
	for _, f := range frames {
		if err := c.WriteJSON(f); err != nil {
			t.Fatal(err)
		}
	}
}

type result struct {
	resp *http.Response
	err  error
}

func (h fixture) start(t *testing.T, c *websocket.Conn, ctx context.Context, agent string) (string, <-chan result) {
	t.Helper()
	response := make(chan result, 1)
	const path = "/api/v1/sessions/a%2Fb/messages"
	const payload = `{"text":"hello"}`
	go func() {
		r, err := h.Do(ctx, "box", agent, "POST", path, []byte(payload))
		response <- result{r, err}
	}()
	f := read(t, c, "request")
	if f.Method != "POST" || f.Path != path || string(f.Data) != payload {
		t.Fatalf("forwarded request %+v", f)
	}
	return f.ID, response
}

func get(t *testing.T, ch <-chan result) result {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(timeout):
		t.Fatal("request hung")
	}
	return result{}
}

func headers(id string) bridge.Frame {
	return bridge.Frame{ID: id, Type: "response", Status: 202, ContentType: "application/json"}
}

func TestMultiplex(t *testing.T) {
	connected := make(chan string, 2)
	h := setup(t, func(id, agent string) error { connected <- id + "/" + agent; return nil })
	a := h.dial(t, "codex")
	b := h.dial(t, "dsh")
	if <-connected != "box/codex" || <-connected != "box/dsh" {
		t.Fatal("mismatched registration")
	}
	if _, resp, err := websocket.DefaultDialer.Dial(h.url+"codex", nil); err == nil || resp == nil || resp.StatusCode != 409 {
		t.Fatalf("duplicate accepted: %v %v", resp, err)
	}
	first, one := h.start(t, a, context.Background(), "codex")
	second, two := h.start(t, a, context.Background(), "codex")
	third, three := h.start(t, b, context.Background(), "dsh")
	if first == second {
		t.Fatal("duplicate request id")
	}
	write(t, a, headers(first), bridge.Frame{ID: first, Type: "chunk", Data: []byte("hi")})
	r := get(t, one)
	if r.err != nil || r.resp.StatusCode != 202 || r.resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers %+v", r)
	}
	defer r.resp.Body.Close()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(r.resp.Body, buf); err != nil || string(buf) != "hi" {
		t.Fatalf("streamed chunk %q %v", buf, err)
	}
	write(t, a, headers(second), bridge.Frame{ID: second, Type: "end"})
	write(t, b, headers(third), bridge.Frame{ID: third, Type: "end"})
	for _, ch := range []<-chan result{two, three} {
		r := get(t, ch)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if body, err := io.ReadAll(r.resp.Body); err != nil || len(body) > 0 {
			t.Fatalf("empty stream %q %v", body, err)
		}
		r.resp.Body.Close()
	}
	write(t, a, bridge.Frame{ID: first, Type: "end"})
	if _, err := r.resp.Body.Read(buf); err != io.EOF {
		t.Fatalf("end %v", err)
	}
}

func TestCancellation(t *testing.T) {
	h := setup(t, nil)
	c := h.dial(t, "codex")
	ctx, cancel := context.WithCancel(context.Background())
	id, ch := h.start(t, c, ctx, "codex")
	cancel()
	if got := get(t, ch); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("canceled %+v", got)
	}
	if read(t, c, "cancel").ID != id {
		t.Fatal("wrong cancellation")
	}
	write(t, c, headers(id), bridge.Frame{ID: id, Type: "end"}) // late response
	id, ch = h.start(t, c, context.Background(), "codex")
	write(t, c, headers(id))
	got := get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	got.resp.Body.Close()
	got.resp.Body.Close()
	if read(t, c, "cancel").ID != id {
		t.Fatal("wrong cancellation")
	}
	id, ch = h.start(t, c, context.Background(), "codex")
	write(t, c, headers(id), bridge.Frame{ID: id, Type: "error"})
	got = get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.resp.Body.Close()
	if _, err := io.ReadAll(got.resp.Body); err == nil {
		t.Fatal("failed stream appeared complete")
	}
}

func TestDisconnectDoesNotReplay(t *testing.T) {
	h := setup(t, nil)
	ctx := context.Background()
	if _, err := h.Do(ctx, "box", "codex", "GET", "/api/v1/sessions", nil); !errors.Is(err, ErrOffline) {
		t.Fatal("missing offline signal")
	}
	c := h.dial(t, "codex")
	id, ch := h.start(t, c, ctx, "codex")
	write(t, c, headers(id))
	got := get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.resp.Body.Close()
	_, waiting := h.start(t, c, ctx, "codex")
	c.Close()
	h.await(t, "codex", false)
	if _, err := io.ReadAll(got.resp.Body); err == nil || errors.Is(err, ErrOffline) {
		t.Fatalf("lost reply %v", err)
	}
	if err := get(t, waiting).err; err == nil || errors.Is(err, ErrOffline) {
		t.Fatalf("lost request %v", err)
	}
	c = h.dial(t, "codex")
	if _, err := h.Do(ctx, "box", "codex", "GET", "/api/v1/browser-session", nil); err == nil {
		t.Fatal("nonbusiness request accepted")
	}
	h.Close()
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("request replayed")
	}
	if h.Online("box", "codex") {
		t.Fatal("still online")
	}
}

func TestSlowConsumerIsolated(t *testing.T) {
	h := setup(t, nil)
	c := h.dial(t, "codex")
	c.SetReadDeadline(time.Now().Add(4 * timeout))
	id, ch := h.start(t, c, context.Background(), "codex")
	write(t, c, headers(id))
	got := get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.resp.Body.Close()
	chunk := bridge.Frame{ID: id, Type: "chunk", Data: make([]byte, bridge.ChunkSize)}
	write(t, c, chunk)

	// Leave the first stream unread. A large response on another stream
	// should fit as long as the HTTP client keeps consuming the data.
	ctx, cancel := context.WithTimeout(context.Background(), 3*timeout)
	defer cancel()
	other, pending := h.start(t, c, ctx, "codex")
	write(t, c, headers(other))
	fast := get(t, pending)
	if fast.err != nil {
		t.Fatal(fast.err)
	}
	defer fast.resp.Body.Close()
	done := make(chan int64, 1)
	go func() {
		n, err := io.Copy(io.Discard, fast.resp.Body)
		if err != nil {
			n = -1
		}
		done <- n
	}()
	const total = 2 * maxBuffered
	for n := 0; n < total; n += bridge.ChunkSize {
		write(t, c, bridge.Frame{ID: other, Type: "chunk", Data: chunk.Data})
	}
	write(t, c, bridge.Frame{ID: other, Type: "end"})
	if n := <-done; n != total {
		t.Fatalf("large response failed, read %d bytes", n)
	}

	for n := 0; n < maxBuffered; n += bridge.ChunkSize {
		write(t, c, chunk)
	}
	if read(t, c, "cancel").ID != id {
		t.Fatal("wrong cancellation")
	}
	if _, err := io.Copy(io.Discard, got.resp.Body); err == nil {
		t.Fatal("truncated stream appeared complete")
	}
	id, ch = h.start(t, c, context.Background(), "codex")
	write(t, c, headers(id), bridge.Frame{ID: id, Type: "end"})
	got = get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	got.resp.Body.Close()
}

func TestRegistrationFailure(t *testing.T) {
	h := setup(t, func(string, string) error { return errors.New("registration failed") })
	conn, _, err := websocket.DefaultDialer.Dial(h.url+"codex", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(timeout))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("registration failure didn't close connection")
	}
	if h.Online("box", "codex") {
		t.Fatal("failed registration reported online")
	}
}

func TestCancelDuringBodyRead(t *testing.T) {
	h := setup(t, nil)
	c := h.dial(t, "codex")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, ch := h.start(t, c, ctx, "codex")
	write(t, c, headers(id))
	got := get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	defer got.resp.Body.Close()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, got.resp.Body)
		done <- err
	}()
	cancel()
	if read(t, c, "cancel").ID != id {
		t.Fatal("wrong cancel")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("read after cancellation: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("body read blocked after cancellation")
	}
}

func TestMalformedStreamsIsolated(t *testing.T) {
	h := setup(t, nil)
	c := h.dial(t, "codex")
	for _, frame := range []bridge.Frame{
		{Type: "end"},
		{Type: "response", Status: 200, ContentType: "text/html"},
		{Type: "chunk", Data: []byte("before headers")},
	} {
		id, ch := h.start(t, c, context.Background(), "codex")
		frame.ID = id
		write(t, c, frame)
		if got := get(t, ch); got.err == nil || errors.Is(got.err, ErrOffline) {
			t.Fatalf("malformed response %+v", got)
		}
		if read(t, c, "cancel").ID != id {
			t.Fatal("wrong cancel")
		}
	}
}

func TestRequestLimitAndRecovery(t *testing.T) {
	h := setup(t, nil)
	c := h.dial(t, "codex")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var waiting []<-chan result
	for i := 0; i < bridge.MaxRequests; i++ {
		_, ch := h.start(t, c, ctx, "codex")
		waiting = append(waiting, ch)
	}
	probe, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	if _, err := h.Do(probe, "box", "codex", "GET", "/api/v1/projects", nil); err == nil || probe.Err() != nil {
		t.Fatalf("limit: %v", err)
	}
	cancel()
	for _, ch := range waiting {
		if !errors.Is(get(t, ch).err, context.Canceled) {
			t.Fatal("waiting request wasn't canceled")
		}
		read(t, c, "cancel")
	}
	id, ch := h.start(t, c, context.Background(), "codex")
	write(t, c, headers(id), bridge.Frame{ID: id, Type: "end"})
	got := get(t, ch)
	if got.err != nil {
		t.Fatal(got.err)
	}
	got.resp.Body.Close()
}

func TestRefuseOversizedRequests(t *testing.T) {
	h := New(nil)
	defer h.Close()
	for _, tc := range []struct {
		path string
		body []byte
	}{
		{"/api/v1/sessions/" + strings.Repeat("a", 64<<10) + "/messages", nil},
		{"/api/v1/sessions/abc/messages", make([]byte, (1<<20)+1)},
	} {
		_, err := h.Do(context.Background(), "box", "codex", "POST", tc.path, tc.body)
		if err == nil || errors.Is(err, ErrOffline) {
			t.Fatalf("oversized request reached routing: %v", err)
		}
	}
}

func TestCloseDuringRegistration(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	h := setup(t, func(string, string) error {
		close(started)
		<-release
		return nil
	})
	c, _, err := websocket.DefaultDialer.Dial(h.url+"codex", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	<-started
	if h.Online("box", "codex") {
		t.Fatal("pending registration online")
	}
	h.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := c.ReadMessage(); err == nil || os.IsTimeout(err) {
		t.Fatalf("registered socket not closed: %v", err)
	}
}

func TestCanceledBeforeDispatch(t *testing.T) {
	p := newPeer(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := p.request(ctx, bridge.Frame{Type: "request", Method: "GET", Path: "/api/v1/projects"})
		done <- err
	}()
	f := <-p.out
	cancel()
	if p.beginSend(f.ID) {
		t.Fatal("dispatched after cancellation")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(p.out) != 0 {
		t.Fatal("sent cancel for undispatched request")
	}
}
