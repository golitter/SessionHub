package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

const (
	maxBuffered  = 2 << 20
	pingInterval = 20 * time.Second
)

type peer struct {
	conn *websocket.Conn
	out  chan bridge.Frame
	done chan struct{}

	mu      sync.Mutex // also guards each exchange, including its response buffer
	next    uint64
	pending map[string]*exchange
}

func newPeer(conn *websocket.Conn) *peer {
	return &peer{
		conn:    conn,
		out:     make(chan bridge.Frame, bridge.MaxRequests*2),
		done:    make(chan struct{}),
		pending: make(map[string]*exchange),
	}
}

func (p *peer) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil {
		return
	}
	for _, x := range p.pending {
		x.finish(io.ErrUnexpectedEOF, false)
	}
	p.pending = nil
	close(p.done)
	p.conn.Close()
}

func (p *peer) request(ctx context.Context, frame bridge.Frame) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.pending == nil {
		return nil, ErrOffline
	}
	// Reserve room for both the request and its potential cancellation.
	// Only writers holding mu enqueue frames. Dequeuing never needs mu.
	if len(p.pending) >= bridge.MaxRequests || len(p.pending)+len(p.out)+2 > cap(p.out) {
		return nil, errors.New("proxy busy")
	}
	p.next++
	frame.ID = strconv.FormatUint(p.next, 10)
	frame.Data = bytes.Clone(frame.Data)
	x := &exchange{peer: p, id: frame.ID, ctx: ctx, wake: sync.NewCond(&p.mu)}
	p.pending[x.id] = x
	x.stopWatch = context.AfterFunc(ctx, func() { x.cancel(ctx.Err()) })
	p.out <- frame
	for x.response == nil && x.err == nil {
		x.wake.Wait()
	}
	if x.response == nil {
		return nil, x.err
	}
	return x.response, nil
}

// A request may be canceled while waiting in the outbound queue.
func (p *peer) beginSend(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	x := p.pending[id]
	if x == nil {
		return false
	}
	if err := x.ctx.Err(); err != nil {
		x.finish(err, false)
		return false
	}
	x.sent = true
	return true
}

func (p *peer) writeLoop() {
	defer p.stop()
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ping.C:
			if err := p.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(bridge.WriteTimeout)); err != nil {
				return
			}
		case f := <-p.out:
			if f.Type == "request" && !p.beginSend(f.ID) {
				continue
			}
			p.conn.SetWriteDeadline(time.Now().Add(bridge.WriteTimeout))
			if err := p.conn.WriteJSON(f); err != nil {
				return
			}
		}
	}
}

func (p *peer) readLoop() {
	p.conn.SetReadLimit(2 * bridge.ChunkSize)
	renew := func(string) error { return p.conn.SetReadDeadline(time.Now().Add(bridge.HeartbeatTimeout)) }
	p.conn.SetPongHandler(renew)
	if renew("") != nil {
		return
	}
	for {
		kind, data, err := p.conn.ReadMessage()
		var f bridge.Frame
		if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &f) != nil || f.ID == "" {
			return
		}
		p.mu.Lock()
		// Frames in flight when a request was canceled may arrive late.
		if x := p.pending[f.ID]; x != nil && x.sent {
			x.receive(f)
		}
		p.mu.Unlock()
	}
}

// The socket reader never waits for a slow HTTP client. Bound unread bytes
// separately for each exchange and notify the client when delivery fails.
type exchange struct {
	peer      *peer
	id        string
	ctx       context.Context
	wake      *sync.Cond
	stopWatch func() bool
	sent      bool
	response  *http.Response
	buffer    bytes.Buffer
	err       error
}

func (x *exchange) receive(f bridge.Frame) {
	switch f.Type {
	case "response":
		if x.response != nil || f.Status < 200 || f.Status > 599 || (f.ContentType != "application/json" && f.ContentType != "application/x-ndjson") {
			break
		}
		x.response = &http.Response{StatusCode: f.Status, Header: make(http.Header), Body: x, ContentLength: -1}
		x.response.Header.Set("Content-Type", f.ContentType)
		x.wake.Broadcast()
		return
	case "chunk":
		if x.response == nil || len(f.Data) > bridge.ChunkSize {
			break
		}
		if x.buffer.Len()+len(f.Data) > maxBuffered {
			x.finish(errors.New("proxy response buffer full"), true)
			return
		}
		x.buffer.Write(f.Data)
		x.wake.Broadcast()
		return
	case "end":
		if x.response == nil {
			break
		}
		x.finish(io.EOF, false)
		return
	case "error":
		x.finish(io.ErrUnexpectedEOF, false)
		return
	}
	x.finish(errors.New("invalid proxy response"), true)
}

// finish runs under peer.mu. Terminal errors are returned after any bytes
// already received, so clients can still identify an accepted turn.
func (x *exchange) finish(err error, notify bool) {
	if x.err != nil {
		return
	}
	x.err = err
	delete(x.peer.pending, x.id)
	x.stopWatch()
	if notify && x.sent {
		x.peer.out <- bridge.Frame{Type: "cancel", ID: x.id}
	}
	x.wake.Broadcast()
}

func (x *exchange) cancel(err error) {
	x.peer.mu.Lock()
	defer x.peer.mu.Unlock()
	x.finish(err, true)
}

func (x *exchange) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	x.peer.mu.Lock()
	defer x.peer.mu.Unlock()
	for x.buffer.Len() == 0 && x.err == nil {
		x.wake.Wait()
	}
	if x.buffer.Len() == 0 {
		return 0, x.err
	}
	return x.buffer.Read(b)
}

func (x *exchange) Close() error {
	x.cancel(io.ErrClosedPipe)
	return nil
}
