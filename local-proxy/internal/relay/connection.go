package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

type connection struct {
	ws     *websocket.Conn
	writes sync.Mutex

	workers sync.WaitGroup
	mu      sync.Mutex
	active  map[string]context.CancelFunc
}

func serveConnection(parent context.Context, ws *websocket.Conn, routes http.Handler) {
	c := connection{ws: ws, active: make(map[string]context.CancelFunc)}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(parent, func() {
		msg := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
		ws.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
		ws.Close()
	})
	defer func() {
		stop()
		cancel()
		ws.Close()
		c.workers.Wait()
	}()

	// A 1 MiB JSON request still fits after base64 encoding and framing.
	ws.SetReadLimit(2 << 20)
	ws.SetReadDeadline(time.Now().Add(bridge.HeartbeatTimeout))
	ws.SetPingHandler(func(data string) error {
		ws.SetReadDeadline(time.Now().Add(bridge.HeartbeatTimeout))
		return ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(bridge.WriteTimeout))
	})
	for {
		kind, data, err := ws.ReadMessage()
		var f bridge.Frame
		if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &f) != nil || f.ID == "" || len(f.ID) > 128 {
			return
		}
		switch f.Type {
		case "cancel":
			c.mu.Lock()
			stopRequest := c.active[f.ID]
			c.mu.Unlock()
			if stopRequest != nil {
				stopRequest()
			}
		case "request":
			if !c.start(ctx, routes, f) {
				return
			}
		default:
			return
		}
	}
}

func (c *connection) start(ctx context.Context, routes http.Handler, f bridge.Frame) bool {
	valid := bridge.ValidRequest(f.Method, f.Path, f.Data)
	c.mu.Lock()
	// Two live requests with the same ID cannot be answered unambiguously.
	if c.active[f.ID] != nil {
		c.mu.Unlock()
		return false
	}
	if len(c.active) >= bridge.MaxRequests || !valid {
		c.mu.Unlock()
		return c.write(ctx, bridge.Frame{Type: "error", ID: f.ID}) == nil
	}
	ctx, cancel := context.WithCancel(ctx)
	c.active[f.ID] = cancel
	c.mu.Unlock()
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.active, f.ID)
			c.mu.Unlock()
		}()
		c.handle(ctx, routes, f)
	}()
	return true
}

func (c *connection) write(ctx context.Context, frame bridge.Frame) error {
	c.writes.Lock()
	defer c.writes.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.ws.SetWriteDeadline(time.Now().Add(bridge.WriteTimeout))
	err := c.ws.WriteJSON(frame)
	if err != nil {
		c.ws.Close()
	}
	return err
}

func (c *connection) handle(ctx context.Context, routes http.Handler, f bridge.Frame) {
	if ctx.Err() != nil {
		return
	}
	// Run the same in-process handler as direct clients. No HTTP client,
	// incoming authentication headers or browser credentials are involved.
	send := func(frame bridge.Frame) error {
		frame.ID = f.ID
		return c.write(ctx, frame)
	}
	defer func() {
		if recover() != nil {
			send(bridge.Frame{Type: "error"})
		}
	}()
	r, err := http.NewRequestWithContext(ctx, f.Method, f.Path, bytes.NewReader(f.Data))
	if err != nil {
		send(bridge.Frame{Type: "error"})
		return
	}
	if f.Method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	w := &responseWriter{header: make(http.Header), send: send}
	routes.ServeHTTP(w, r)
	w.WriteHeader(http.StatusOK)
	if w.err == nil {
		send(bridge.Frame{Type: "end"})
	}
}
