package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// Use the installed Web Host, native permission service and tools. Only
// the local model is simulated. Each test gets its own home and workspace.
func startApprovalFixture(t *testing.T, mode string, reply func() string) (*Adapter, context.Context) {
	t.Helper()
	exe := os.Getenv("SESSIONHUB_TEST_DSH")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_DSH for the isolated native host test")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("DSH_TELEMETRY_DISABLED", "1")
	t.Setenv("DSH_PERMISSION_MODE", mode)
	t.Setenv("DEEPSEEK_API_KEY", "sessionhub-loopback-fixture")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		var body struct{ Tools []struct{ Name string } }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid model input", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, tool := range body.Tools {
			if tool.Name == "write" {
				io.WriteString(w, reply())
				return
			}
		}
		io.WriteString(w, modelResponse) // e.g. title generation
	}))
	t.Cleanup(model.Close)
	t.Setenv("DEEPSEEK_BASE_URL", model.URL)
	a, err := Start(ctx, exe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, ctx
}

func TestNativeApprovalWorkspaceDSH(t *testing.T) {
	var step atomic.Int32
	a, ctx := startApprovalFixture(t, "workspace-write", func() string {
		switch step.Add(1) {
		case 1:
			return toolResponse("write", `{"file_path":"ordinary.txt","content":"ordinary"}`)
		case 2:
			shell := "bash"
			if runtime.GOOS == "windows" {
				shell = "pwsh"
			}
			return strings.ReplaceAll(toolResponse(shell, `{"command":"printf fixture","description":"Print fixture","sandbox_permissions":"danger-full-access","justification":"test command"}`), "call_fixture", "call_second")
		default:
			return modelResponse
		}
	})
	cwd := t.TempDir()
	shown := false
	req := session.WithApprovalHandler(ctx, func(_ context.Context, _ session.Event, info session.Approval) string {
		if shown || info.Kind != "command" || info.AllowTurn || !strings.Contains(info.Detail, "printf fixture") ||
			!strings.Contains(info.Detail, "danger-full-access") || !strings.Contains(info.Reason, "test command") {
			t.Fatalf("unexpected approval: %+v", info)
		}
		shown = true
		return "decline"
	})
	if err := a.StartSession(req, cwd, "workspace fixture", func(session.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(cwd, "ordinary.txt")); err != nil || string(data) != "ordinary" || !shown {
		t.Fatalf("workspace write %q %v, command approval shown=%t", data, err, shown)
	}
}

func TestNativeApprovalDSH(t *testing.T) {
	var asked atomic.Bool
	a, ctx := startApprovalFixture(t, "read-only", func() string {
		if asked.CompareAndSwap(false, true) {
			return toolResponse("write", `{"file_path":"fixture.txt","content":"approved","sandbox_permissions":"workspace-write","justification":"write fixture"}`)
		}
		return modelResponse
	})
	// Leave a second agent with exactly the same callId and reason pending.
	// Every later WS connection will receive its request before its own.
	var foreign struct{ SessionID string }
	if err := a.call(ctx, "session/create", map[string]string{"cwd": t.TempDir()}, &foreign); err != nil {
		t.Fatal(err)
	}
	if err := a.submit(ctx, foreign.SessionID, "other", "write fixture"); err != nil {
		t.Fatal(err)
	}
	wait := func(t *testing.T, id, want string) {
		t.Helper()
		var state struct{ Reason string }
		if err := a.call(ctx, "session/wait", map[string]any{"sessionId": id, "timeoutMs": 10000, "maxMessages": 1}, &state); err != nil || state.Reason != want {
			t.Fatalf("wait got %q, want %q, err %v", state.Reason, want, err)
		}
	}
	wait(t, foreign.SessionID, "input-required")
	for _, action := range []string{"accept", "decline", "disable", "disconnect", "stop", "early-disconnect"} {
		t.Run(action, func(t *testing.T) {
			asked.Store(false)
			cwd := t.TempDir()
			var owner session.Event
			shown := false
			req, disconnect := context.WithCancel(ctx)
			defer disconnect()
			if action != "disable" {
				req = session.WithApprovalHandler(req, func(prompt context.Context, event session.Event, info session.Approval) string {
					if owner.SessionID == "" || owner.RequestID == "" || owner.SessionID != event.SessionID || owner.RequestID != event.RequestID ||
						event.TurnID != "" || shown || info.AllowTurn || info.Cwd != cwd || info.Kind != "file" ||
						!strings.Contains(info.Detail, "fixture.txt") || !strings.Contains(info.Detail, "approved") ||
						!strings.Contains(info.Detail, "workspace-write") || !strings.Contains(info.Reason, "write fixture") {
						t.Fatalf("unexpected approval: %+v %+v", event, info)
					}
					shown = true
					switch action {
					case "stop":
						if err := owner.Stop(ctx); err != nil {
							t.Fatal(err)
						}
						select {
						case <-prompt.Done():
						case <-time.After(3 * time.Second):
							t.Fatal("native Stop did not withdraw the approval")
						}
						return "accept" // late clicks must not grant
					case "disconnect":
						disconnect()
						return "accept"
					}
					return action
				})
			}
			err := a.StartSession(req, cwd, "write fixture", func(e session.Event) error {
				if e.Type == "turn.accepted" {
					owner = e
					if action == "early-disconnect" {
						disconnect()
					}
				}
				return nil
			})
			if action == "disconnect" || action == "early-disconnect" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("disconnect: %v", err)
				}
				deadline := time.Now().Add(6 * time.Second)
				for action == "early-disconnect" && time.Now().Before(deadline) {
					var state struct{ Running bool }
					if err := a.call(ctx, "session/state", map[string]string{"sessionId": owner.SessionID}, &state); err != nil {
						t.Fatal(err)
					}
					if !state.Running {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				wait(t, owner.SessionID, "idle")
			} else if action == "stop" {
				if err == nil || err.Error() != "已停止生成" {
					t.Fatalf("stop: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if shown != (action != "disable" && action != "early-disconnect") {
				t.Fatalf("approval shown=%t", shown)
			}
			data, err := os.ReadFile(filepath.Join(cwd, "fixture.txt"))
			if action == "accept" {
				if err != nil || string(data) != "approved" {
					t.Fatalf("native write: %q %v", data, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected write: %q %v", data, err)
			}
			var log struct{ Records []record }
			if err := a.call(ctx, "session/events", map[string]any{"address": map[string]string{"kind": "session", "sessionId": owner.SessionID}, "maxMessages": 50}, &log); err != nil {
				t.Fatal(err)
			}
			want := "rejected"
			if action == "accept" {
				want = "allowed-once"
			}
			if action == "stop" {
				want = "cancelled"
			}
			var decision struct{ Outcome string }
			for _, rec := range log.Records {
				if rec.Event.Type == "approval/decided" {
					if err := json.Unmarshal(rec.Event.Data, &decision); err != nil {
						t.Fatal(err)
					}
				}
			}
			if decision.Outcome != want {
				t.Fatalf("native outcome: got %q, want %q", decision.Outcome, want)
			}
		})
	}
	wait(t, foreign.SessionID, "input-required")
}
