// Package relay serves the local business API over an outbound WebSocket.
package relay

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/internal/bridge"
)

type Client struct {
	endpoint string
	token    string
}

func New(server, proxyID, agent, token string) (*Client, error) {
	if server == "" || proxyID == "" {
		return nil, errors.New("provide -server and -proxy-id together")
	}
	if !bridge.ValidID(proxyID) {
		return nil, errors.New("invalid -proxy-id")
	}
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(server, "?#") ||
		(u.Scheme != "wss" && !(u.Scheme == "ws" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("-server requires wss:// or ws:// with a loopback IP, without credentials, query or fragment")
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
			return nil, errors.New("-server requires a valid port")
		}
	}
	if !bridge.ValidToken(token) {
		return nil, errors.New("set SESSIONHUB_PROXY_TOKEN to at least 32 visible ASCII characters")
	}
	endpoint := strings.TrimRight(u.String(), "/") + "/api/v1/connect/" + proxyID + "/" + agent
	return &Client{endpoint: endpoint, token: token}, nil
}

func (c *Client) dial(ctx context.Context) (*websocket.Conn, error) {
	// Gorilla bounds the upgrade with a deadline, but a canceled context
	// alone cannot interrupt a pending HTTP response on an open TCP socket.
	var stop func() bool
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		NetDialContext: func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(dialCtx, network, addr)
			if err == nil {
				stop = context.AfterFunc(ctx, func() { conn.Close() })
			}
			return conn, err
		},
	}
	ws, _, err := dialer.DialContext(ctx, c.endpoint, http.Header{"Authorization": {"Bearer " + c.token}})
	if stop != nil {
		stop()
	}
	return ws, err
}

// Run keeps direct HTTP service independent of server availability. A new
// connection never replays requests from an earlier one.
func (c *Client) Run(ctx context.Context, routes http.Handler) {
	delay := time.Second
	for ctx.Err() == nil {
		if ws, err := c.dial(ctx); err == nil {
			connected := time.Now()
			serveConnection(ctx, ws, routes)
			if time.Since(connected) >= bridge.HeartbeatTimeout {
				delay = time.Second
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(2*delay, 30*time.Second)
		}
	}
}
