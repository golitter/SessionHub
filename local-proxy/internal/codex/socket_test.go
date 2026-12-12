package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

func TestValidateSocketRejectsNonSockets(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "relative.sock", dir, file, filepath.Join(dir, "missing")} {
		if _, err := socketTarget(path); err == nil {
			t.Fatalf("accepted non-socket %q", path)
		}
	}
}

// Use a real Unix WebSocket. Drive the adapter through RPCs and observe
// everything it sends, including any stray response to another client.
func socketAdapter(t *testing.T, home string, handle func(*websocket.Conn, message) error) Adapter {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket mode")
	}
	dir, err := os.MkdirTemp("", "sh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	if errors.Is(err, os.ErrPermission) || os.IsPermission(err) {
		t.Skipf("Unix sockets unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := socketTarget(path); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	if home == "" {
		home = dir
	}
	t.Setenv("CODEX_HOME", dir)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var upgrade websocket.Upgrader
		conn, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var req message
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			switch req.Method {
			case "initialize":
				err = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]string{"codexHome": home}})
			case "initialized":
				continue
			default:
				err = handle(conn, req)
			}
			if err != nil {
				t.Errorf("shared RPC %s: %v", req.Method, err)
				return
			}
		}
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return Adapter{SocketPath: path, Executable: filepath.Join(dir, "must-not-launch")}
}

func TestSharedSocketNoFallbackOrCrossHome(t *testing.T) {
	a := testAdapter(t, "list-models")
	a.SocketPath = filepath.Join(t.TempDir(), "gone")
	if _, err := a.ListSessions(context.Background(), "", session.PageOptions{Limit: 2, Cursor: "previous-list"}); err == nil {
		t.Fatal("silently launched a separate process after socket failure")
	}
	a = socketAdapter(t, t.TempDir(), func(_ *websocket.Conn, m message) error {
		return fmt.Errorf("issued %s to a different profile", m.Method)
	})
	if _, err := a.ListSessions(context.Background(), "", session.PageOptions{}); err == nil || !strings.Contains(err.Error(), "CODEX_HOME") {
		t.Fatalf("expected profile mismatch, got %v", err)
	}
}

func TestSharedSocketDialsShortTargetOfLongAlias(t *testing.T) {
	a := socketAdapter(t, "", func(conn *websocket.Conn, req message) error {
		if req.Method != "thread/list" {
			return fmt.Errorf("unexpected %s", req.Method)
		}
		return conn.WriteJSON(message{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)})
	})
	alias := filepath.Join(t.TempDir(), strings.Repeat("a", 118))
	if err := os.Symlink(a.SocketPath, alias); err != nil {
		t.Fatal(err)
	}
	a.SocketPath = alias
	if _, err := a.ListSessions(context.Background(), "", session.PageOptions{}); err != nil {
		t.Fatalf("socket alias: %v", err)
	}
}

func TestSharedSocketCancelDoesNotRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a := socketAdapter(t, "", func(conn *websocket.Conn, req message) error {
		if req.Method != "thread/list" {
			return fmt.Errorf("unexpected %s on a read-only operation", req.Method)
		}
		// Do not reply to the outstanding RPC. Closing our WebSocket must
		// unblock the waiting call without terminating the shared listener.
		cancel()
		return nil
	})
	if _, err := a.ListSessions(ctx, "", session.PageOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := socketTarget(a.SocketPath); err != nil {
		t.Fatal(err)
	}
}

func TestSharedSocketStopsBeforeSteeringAnotherTurn(t *testing.T) {
	for _, phase := range []string{"thread/read", "thread/resume", "unknown"} {
		t.Run(phase, func(t *testing.T) {
			a := socketAdapter(t, "", func(conn *websocket.Conn, m message) error {
				if m.Method != "thread/read" && m.Method != "thread/resume" {
					return fmt.Errorf("unexpected %s for busy thread", m.Method)
				}
				state := "idle"
				if m.Method == phase {
					state = "active"
				} else if phase == "unknown" {
					state = "future-status"
				} else if phase == "thread/read" {
					return fmt.Errorf("resumed an active thread")
				}
				result := fmt.Sprintf(`{"thread":{"id":"t","status":{"type":%q}}}`, state)
				return conn.WriteJSON(message{ID: m.ID, Result: json.RawMessage(result)})
			})
			err := a.SendSessionMessage(context.Background(), "t", "hello", func(e session.Event) error { return fmt.Errorf("unexpected %v", e) })
			if phase == "unknown" {
				if err == nil || errors.Is(err, session.ErrActiveWriter) {
					t.Fatalf("expected rejection without queue offer, got %v", err)
				}
			} else if !errors.Is(err, session.ErrActiveWriter) {
				t.Fatalf("expected explicit queue confirmation for busy thread, got %v", err)
			}
		})
	}
}

func TestSharedSocketSystemErrorRequiresLastFailedTurn(t *testing.T) {
	const failed = `{"id":"prev","status":"failed"}`
	for _, tc := range []struct {
		name, last, resumed string
		want                error
	}{
		{"failed", failed, "systemError", nil},
		{"active after read", failed, "active", session.ErrActiveWriter},
		{"unknown after read", failed, "future-status", session.ErrBusy},
		{"new turn after read", `{"id":"other","status":"inProgress"}`, "systemError", session.ErrBusy},
		{"ongoing", `{"id":"prev","status":"inProgress"}`, "", session.ErrBusy},
		{"unknown", `{"id":"prev","status":"unknown"}`, "", session.ErrBusy},
		{"unrelated error", `{"id":"prev","status":"completed"}`, "", session.ErrBusy},
		{"missing turn", "", "", session.ErrBusy},
		{"missing id", `{"status":"failed"}`, "", session.ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resumed := false
			a := socketAdapter(t, "", func(conn *websocket.Conn, req message) error {
				reply := func(raw string) error { return conn.WriteJSON(message{ID: req.ID, Result: json.RawMessage(raw)}) }
				switch req.Method {
				case "thread/read":
					return reply(`{"thread":{"id":"t","status":{"type":"systemError"}}}`)
				case "thread/turns/list":
					var params struct {
						ThreadID, SortDirection, ItemsView string
						Limit                              int
					}
					if json.Unmarshal(req.Params, &params) != nil || params.ThreadID != "t" ||
						params.Limit != 1 || params.SortDirection != "desc" || params.ItemsView != "notLoaded" {
						return fmt.Errorf("expected only the most recent turn status, got %s", req.Params)
					}
					if !resumed && tc.resumed != "" {
						return reply(`{"data":[` + failed + `]}`)
					}
					return reply(`{"data":[` + tc.last + `]}`)
				case "thread/resume":
					if tc.resumed == "" {
						return fmt.Errorf("unexpected resume with unconfirmed status")
					}
					resumed = true
					return reply(fmt.Sprintf(`{"thread":{"id":"t","status":{"type":%q}}}`, tc.resumed))
				case "turn/start":
					if tc.want != nil {
						return fmt.Errorf("unexpected turn start")
					}
					if err := reply(`{"turn":{"id":"new"}}`); err != nil {
						return err
					}
					return conn.WriteMessage(websocket.TextMessage, []byte(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"new","status":"completed"}}}`))
				default:
					return fmt.Errorf("unexpected RPC %s", req.Method)
				}
			})
			err := a.SendSessionMessage(context.Background(), "t", "next", func(session.Event) error { return nil })
			if !errors.Is(err, tc.want) || (tc.want == session.ErrBusy && errors.Is(err, session.ErrActiveWriter)) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestSharedSocketOnlyHandlesItsOwnTurn(t *testing.T) {
	cwd := t.TempDir()
	for _, newThread := range []bool{true, false} {
		t.Run(fmt.Sprintf("new=%t", newThread), func(t *testing.T) {
			a := socketAdapter(t, "", func(conn *websocket.Conn, m message) error {
				reply := func(raw string) error { return conn.WriteJSON(message{ID: m.ID, Result: json.RawMessage(raw)}) }
				send := func(raw string) error { return conn.WriteMessage(websocket.TextMessage, []byte(raw)) }
				switch m.Method {
				case "thread/start", "thread/read", "thread/resume":
					if (m.Method == "thread/start") != newThread {
						return fmt.Errorf("unexpected %s", m.Method)
					}
					if err := send(`{"id":20,"method":"item/fileChange/requestApproval","params":{"threadId":"other","turnId":"turn"}}`); err != nil {
						return err
					}
					return reply(fmt.Sprintf(`{"thread":{"id":"t","cwd":%q,"status":{"type":"idle"}}}`, cwd))
				case "turn/start":
					for _, frame := range []string{
						`{"id":21,"method":"item/permissions/requestApproval","params":{"threadId":"t","turnId":"other"}}`,
						`{"id":22,"method":"item/commandExecution/requestApproval","params":{}}`,
						`{"method":"item/agentMessage/delta","params":{"threadId":"other","turnId":"turn","delta":"foreign"}}`,
						`{"method":"thread/status/changed","params":{"threadId":"t","status":{"type":"idle"}}}`,
						`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"other","status":"failed"}}}`,
						`{"method":"turn/completed","params":{"threadId":"t","turnId":"turn","turn":{"id":"other","status":"failed"}}}`,
						`{"id":23,"method":"item/commandExecution/requestApproval","params":{"threadId":"t","turnId":"turn"}}`,
					} {
						if err := send(frame); err != nil {
							return err
						}
					}
					return reply(`{"turn":{"id":"turn"}}`)
				case "":
					if string(m.ID) != "23" || string(m.Result) != `{"decision":"decline"}` {
						return fmt.Errorf("unexpected reply %+v", m)
					}
					return send(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"turn","status":"completed"}}}`)
				default:
					return fmt.Errorf("unexpected %s", m.Method)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			var events []string
			emit := func(e session.Event) error {
				events = append(events, e.Type+e.Method)
				return nil
			}
			var err error
			want := "turn.accepted codex.eventturn/completed"
			if newThread {
				err = a.StartSession(ctx, cwd, "hello", emit)
				want = "session.created " + want
			} else {
				err = a.SendSessionMessage(ctx, "t", "hello", emit)
			}
			if err != nil || strings.Join(events, " ") != want {
				t.Fatalf("events: %v, err: %v", events, err)
			}
		})
	}
}
