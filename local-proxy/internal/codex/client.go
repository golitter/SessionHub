package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

const (
	requestTimeout = 30 * time.Second
	closeTimeout   = 2 * time.Second
)

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("%s (%d)", e.Message, e.Code)
}

type received struct {
	message message
	err     error
}

// Each operation owns one App Server connection. A turn interrupt may
// overlap an approval response on that connection.
type client struct {
	writeMu sync.Mutex
	socket  *websocket.Conn
	stdin   io.WriteCloser
	stdout  *io.PipeReader
	inbox   <-chan received
	exited  <-chan struct{}
	cancel  context.CancelFunc
	nextID  uint64
}

func (a Adapter) open(ctx context.Context) (*client, error) {
	return a.openWithCapabilities(ctx, nil)
}

func (a Adapter) openWithCapabilities(ctx context.Context, capabilities map[string]bool) (*client, error) {
	if a.SocketPath != "" {
		return openSocket(ctx, a.SocketPath, capabilities)
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd, err := codexCommand(ctx, a.Executable)
	if err != nil {
		cancel()
		return nil, err
	}
	cmd.Stderr = a.Stderr
	cmd.Env = session.AgentEnvironment(cmd.Environ())
	cmd.WaitDelay = closeTimeout
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, writer := io.Pipe()
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		cancel()
		stdin.Close()
		stdout.Close()
		writer.Close()
		return nil, fmt.Errorf("start Codex: %w", err)
	}

	inbox := make(chan received, 32)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		writer.CloseWithError(cmd.Wait())
	}()
	go func() {
		defer close(inbox)
		decoder := json.NewDecoder(stdout)
		for {
			var msg message
			err := decoder.Decode(&msg)
			select {
			case inbox <- received{message: msg, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	c := &client{stdin: stdin, stdout: stdout, inbox: inbox, exited: exited, cancel: cancel}
	if err := c.initialize(ctx, capabilities); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func codexCommand(ctx context.Context, executable string) (*exec.Cmd, error) {
	name := executable
	if name == "" {
		name = "codex"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("find Codex: %w", err)
	}
	args := []string{"app-server", "--listen", "stdio://"}
	extension := strings.ToLower(filepath.Ext(path))
	if runtime.GOOS != "windows" || (extension != ".cmd" && extension != ".bat") {
		return exec.CommandContext(ctx, path, args...), nil
	}
	if executable != "" {
		return nil, errors.New("on Windows, use -codex with the native codex.exe or let SessionHub find the Codex launcher on PATH")
	}
	interpreter, err := exec.LookPath("cmd.exe")
	if err != nil {
		return nil, fmt.Errorf("find Windows interpreter for Codex launcher: %w", err)
	}
	// The interpreter receives fixed arguments. Prompts and IDs travel through stdin.
	return exec.CommandContext(ctx, interpreter, append([]string{"/d", "/c", "codex"}, args...)...), nil
}

func (c *client) close() {
	if c.socket != nil {
		c.socket.Close()
		return
	}
	c.stdin.Close()
	// Drain trailing stdout while Codex exits, so a full inbox cannot block it.
	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()
drain:
	for inbox := c.inbox; ; {
		select {
		case <-c.exited:
			break drain
		case <-timer.C:
			break drain
		case _, open := <-inbox:
			if !open {
				inbox = nil
			}
		}
	}
	c.cancel()
	c.stdout.Close()
	<-c.exited
}

func (c *client) initialize(ctx context.Context, capabilities map[string]bool) error {
	params := map[string]any{
		"clientInfo": map[string]string{"name": "sessionhub", "title": "SessionHub", "version": "0.1.0"},
	}
	if capabilities != nil {
		params["capabilities"] = capabilities
	}
	var info struct {
		Home string `json:"codexHome"`
	}
	var result any
	if c.socket != nil {
		result = &info
	}
	if err := c.call(ctx, "initialize", params, result, nil); err != nil {
		return err
	}
	if c.socket != nil && !sameCodexHome(info.Home) {
		return errors.New("shared Codex App Server does not match CODEX_HOME")
	}
	return c.write(ctx, message{Method: "initialized"})
}

func (c *client) call(ctx context.Context, method string, params any, result any, notify func(message)) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.nextID++
	id := strconv.FormatUint(c.nextID, 10)
	if err := c.write(ctx, message{ID: json.RawMessage(id), Method: method, Params: data}); err != nil {
		return fmt.Errorf("write Codex %s: %w", method, err)
	}
	for {
		msg, err := c.next(ctx)
		if err != nil {
			return fmt.Errorf("wait for Codex %s: %w", method, err)
		}
		if msg.Method != "" {
			if notify != nil {
				notify(msg)
			}
			continue
		}
		if string(msg.ID) != id {
			return fmt.Errorf("Codex %s returned an unexpected response ID", method)
		}
		if msg.Error != nil {
			return fmt.Errorf("Codex %s: %w", method, msg.Error)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	}
}

func (c *client) write(ctx context.Context, msg message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.socket != nil {
		return c.socketIO(ctx, func() error { return c.socket.WriteJSON(msg) })
	}
	// This connection belongs to one operation. Closing stdin interrupts a
	// blocked write when that operation or its RPC expires.
	stop := context.AfterFunc(ctx, func() {
		c.cancel()
		c.stdin.Close()
	})
	defer stop()
	err := json.NewEncoder(c.stdin).Encode(msg)
	if contextErr := ctx.Err(); contextErr != nil {
		return contextErr
	}
	return err
}

func (c *client) next(ctx context.Context) (message, error) {
	return c.read(ctx, false)
}

func (c *client) read(ctx context.Context, interactive bool) (message, error) {
	if c.socket != nil {
		// Shared server requests must wait for the confirmed thread and turn
		// IDs. The stdio path below can decline requests immediately.
		var msg message
		err := c.socketIO(ctx, func() error { return c.socket.ReadJSON(&msg) })
		return msg, err
	}
	for {
		select {
		case <-ctx.Done():
			return message{}, ctx.Err()
		case item, open := <-c.inbox:
			if err := ctx.Err(); err != nil {
				return message{}, err
			}
			if !open || errors.Is(item.err, io.EOF) {
				return message{}, errors.New("Codex App Server closed")
			}
			if item.err != nil {
				return message{}, fmt.Errorf("read Codex App Server: %w", item.err)
			}
			msg := item.message
			if interactive || msg.Method == "" || len(msg.ID) == 0 {
				return msg, nil
			}
			if err := c.decline(ctx, msg); err != nil {
				return message{}, err
			}
		}
	}
}

func (c *client) decline(ctx context.Context, msg message) error {
	reply := message{ID: msg.ID}
	switch msg.Method {
	case commandApproval, fileApproval:
		reply.Result = json.RawMessage(`{"decision":"decline"}`)
	case permissionApproval:
		reply.Result = json.RawMessage(`{"permissions":{},"scope":"turn"}`)
	default:
		reply.Error = &rpcError{Code: -32601, Message: "Unsupported Codex request."}
	}
	return c.write(ctx, reply)
}
