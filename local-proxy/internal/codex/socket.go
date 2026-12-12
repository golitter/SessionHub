package codex

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

// CheckSocket verifies the listener and profile before advertising a web
// address or sending a startup notification. No threads are opened.
func CheckSocket(ctx context.Context, path string) error {
	c, err := openSocket(ctx, path, nil)
	if err != nil {
		return fmt.Errorf("-codex-socket: %w", err)
	}
	c.close()
	return nil
}

func socketTarget(path string) (string, error) {
	if runtime.GOOS == "windows" {
		return "", errors.New("shared Codex requires a Unix host")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("provide an absolute Unix socket path")
	}
	// Codex can publish a long alias for a shorter per-process address.
	// Dial the short target, resolving it again after each daemon restart.
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return "", errors.New("expected a Unix socket")
	}
	return target, nil
}

func openSocket(ctx context.Context, path string, capabilities map[string]bool) (*client, error) {
	target, err := socketTarget(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	// Only the WebSocket HTTP handshake uses "localhost". There is no
	// TCP fallback or environment proxy, even if the upgrade fails.
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", target)
	if err != nil {
		return nil, fmt.Errorf("connect to shared Codex App Server: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	dialer := websocket.Dialer{
		NetDialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}
	ws, _, err := dialer.DialContext(ctx, "ws://localhost/", nil)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("open shared Codex WebSocket: %w", err)
	}
	c := &client{socket: ws}
	if err := c.initialize(ctx, capabilities); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func sameCodexHome(remote string) bool {
	if !filepath.IsAbs(remote) {
		return false
	}
	local := os.Getenv("CODEX_HOME")
	if local == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		local = filepath.Join(home, ".codex")
	}
	expected, err := os.Stat(local)
	if err != nil || !expected.IsDir() {
		return false
	}
	actual, err := os.Stat(remote)
	return err == nil && os.SameFile(expected, actual)
}

// One WebSocket serves a single operation. Interrupting that socket leaves
// the shared daemon, other clients and any running turn intact.
func (c *client) socketIO(ctx context.Context, op func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { c.socket.Close() })
	defer stop()
	err := op()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("shared Codex WebSocket: %w", err)
	}
	return nil
}

func (c *client) checkBeforeResume(ctx context.Context, id string) error {
	var result openedThread
	if err := c.call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false}, &result, nil); err != nil {
		return err
	}
	if result.Thread.ID != id {
		return errors.New("Codex returned a different session ID")
	}
	if result.Thread.Status.Type == "notLoaded" {
		return nil
	}
	return c.requireIdle(ctx, result.Thread)
}

func (c *client) requireIdle(ctx context.Context, t thread) error {
	switch t.Status.Type {
	case "idle":
		return nil
	case "active":
		return session.ErrActiveWriter
	case "systemError":
		// Codex can keep reporting systemError after a failed model request
		// until the next turn starts. Confirm the failure before resuming
		// and again before sending the user's new message.
		var recent pageResult[turn]
		if err := c.call(ctx, "thread/turns/list", map[string]any{
			"threadId": t.ID, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded",
		}, &recent, nil); err != nil {
			return err
		}
		if len(recent.Data) == 1 && recent.Data[0].ID != "" && recent.Data[0].Status == "failed" {
			return nil
		}
	}
	return fmt.Errorf("%w: cannot confirm idle Codex thread", session.ErrBusy)
}
