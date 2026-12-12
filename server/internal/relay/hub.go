// Package relay multiplexes session requests over authenticated outbound
// connections from local proxies. A request always stays on its original socket.
package relay

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

// ErrOffline guarantees that the request never reached the proxy.
var ErrOffline = errors.New("proxy offline")

type target struct{ id, agent string }

type registration struct {
	peer  *peer
	ready bool
}

type Hub struct {
	mu        sync.Mutex
	peers     map[target]registration // nil after Close
	onConnect func(id, agent string) error
}

func New(onConnect func(id, agent string) error) *Hub {
	return &Hub{peers: make(map[target]registration), onConnect: onConnect}
}

func (h *Hub) lookup(key target) *peer {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.peers[key]; r.ready {
		return r.peer
	}
	return nil
}

func (h *Hub) Online(proxyID, agent string) bool {
	return h.lookup(target{proxyID, agent}) != nil
}

func (h *Hub) update(key target, r registration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.peers == nil {
		return false
	}
	h.peers[key] = r
	return true
}

// Connect handles an already authenticated upgrade. Reserve the slot before
// upgrading, without holding up other peers during registration.
func (h *Hub) Connect(w http.ResponseWriter, r *http.Request, proxyID, agent string) {
	key := target{proxyID, agent}
	h.mu.Lock()
	if _, busy := h.peers[key]; busy || h.peers == nil {
		h.mu.Unlock()
		http.Error(w, "connection unavailable", http.StatusConflict)
		return
	}
	h.peers[key] = registration{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.peers, key)
		h.mu.Unlock()
	}()
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	p := newPeer(conn)
	// Shutdown must also release upgraded sockets while the registry writes.
	if !h.update(key, registration{peer: p}) {
		return
	}
	if h.onConnect != nil && h.onConnect(proxyID, agent) != nil {
		return
	}

	if !h.update(key, registration{peer: p, ready: true}) {
		return
	}
	go p.writeLoop()
	p.readLoop()
	p.stop()
}

// Close disconnects active peers and wakes all in-flight requests.
func (h *Hub) Close() {
	h.mu.Lock()
	peers := h.peers
	h.peers = nil
	h.mu.Unlock()
	for _, r := range peers {
		if r.peer != nil {
			r.peer.stop()
		}
	}
}

// Do forwards a single operation and waits for its headers. The caller must
// close the response body. A truncated stream terminates with a non-EOF error.
func (h *Hub) Do(ctx context.Context, proxyID, agent, method, path string, body []byte) (*http.Response, error) {
	if !bridge.ValidRequest(method, path, body) {
		return nil, errors.New("unsupported session request")
	}
	p := h.lookup(target{proxyID, agent})
	if p == nil {
		return nil, ErrOffline
	}
	return p.request(ctx, bridge.Frame{Type: "request", Method: method, Path: path, Data: body})
}
