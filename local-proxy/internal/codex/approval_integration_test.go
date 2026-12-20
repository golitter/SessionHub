//go:build unix

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// The only model endpoint is a loopback fixture. Both transports use
// temporary homes, dummy credentials and a clean process environment.
func TestNativeApproval(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_CODEX_SOCKET")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_CODEX_SOCKET to the local Codex executable")
	}
	for _, mode := range []string{"decline", "accept", "patch", "stdio", "workspace", "permissions", "stop", "activity"} {
		t.Run(mode, func(t *testing.T) { nativeApprovalTest(t, exe, mode) })
	}
}

func nativeApprovalTest(t *testing.T, exe, mode string) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	tool := "exec_command"
	var args any = map[string]string{"cmd": "printf fixture", "sandbox_permissions": "require_escalated", "justification": "test approval"}
	switch mode {
	case "patch":
		args = map[string]string{"cmd": "apply_patch <<'PATCH'\n*** Begin Patch\n*** Add File: .git/fixture.txt\n+hello approval\n*** End Patch\nPATCH"}
	case "workspace":
		args = map[string]string{"cmd": "printf fixture > fixture.txt"}
	case "permissions":
		tool = "request_permissions"
		args = map[string]any{"reason": "test approval", "permissions": map[string]any{"file_system": map[string]any{"write": []string{".git/fixture.txt"}}}}
	}
	arguments, _ := json.Marshal(args)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Input []struct{ Type, Output string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("read model input: %v", err)
		}
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_%d\"}}\n\n", n)
		if n == 1 {
			argumentJSON, _ := json.Marshal(string(arguments))
			fmt.Fprintf(w, `event: response.output_item.done
data: {"type":"response.output_item.done","item":{"type":"function_call","name":%q,"call_id":"call_1","arguments":%s}}

`, tool, argumentJSON)
		} else {
			output := ""
			for _, i := range body.Input {
				if i.Type == "function_call_output" {
					output = i.Output
				}
			}
			if mode == "permissions" {
				if !strings.Contains(output, `"scope":"turn"`) || !strings.Contains(output, ".git/fixture.txt") {
					t.Errorf("wrong permission scope: %s", output)
				}
			} else if mode == "accept" || mode == "activity" {
				if !strings.Contains(output, "fixture") {
					t.Errorf("expected command output: %s", output)
				}
			} else if mode != "workspace" && !strings.Contains(output, "rejected by user") {
				t.Errorf("expected native rejection: %s", output)
			}
			fmt.Fprint(w, `event: response.output_item.done
data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}}

`)
		}
		fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n", n)
	}))
	t.Cleanup(model.Close)
	var a Adapter
	var project string
	if mode == "stdio" || mode == "permissions" {
		root, dir := nativeProject(t, model.URL)
		project = dir
		t.Setenv("SESSIONHUB_FIXTURE_CODEX", exe)
		t.Setenv("SESSIONHUB_FIXTURE_ROOT", root)
		t.Setenv("SESSIONHUB_FIXTURE_MODE", mode)
		a.Executable = filepath.Join(root, "stdio")
		if err := os.WriteFile(a.Executable, []byte(`#!/bin/sh
root="$SESSIONHUB_FIXTURE_ROOT"
cd "$root/project" || exit 1
if [ "$SESSIONHUB_FIXTURE_MODE" = permissions ]; then
  set -- --enable request_permissions_tool "$@"
fi
exec env -i PATH="$PATH" HOME="$root" CODEX_HOME="$root/data" TMPDIR="$root/tmp" XDG_RUNTIME_DIR="$root/tmp" SESSIONHUB_LOCAL_FIXTURE=test "$SESSIONHUB_FIXTURE_CODEX" "$@"
`), 0700); err != nil {
			t.Fatal(err)
		}
	} else {
		a, project = nativeSocket(t, ctx, exe, model.URL)
	}
	if mode == "patch" || mode == "permissions" {
		if err := os.Mkdir(filepath.Join(project, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	var prompts int
	var sessionID string
	var live []session.Activity
	if mode == "activity" {
		ctx = session.WithActivity(ctx)
	}
	var stop func(context.Context) error
	stopped := make(chan error, 1)
	ctx = session.WithApprovalHandler(ctx, func(prompt context.Context, e session.Event, p session.Approval) string {
		prompts++
		if e.SessionID == "" || e.TurnID == "" || p.Cwd != project || p.AllowTurn != (mode == "permissions") {
			t.Errorf("unexpected prompt: %+v", p)
			return "decline"
		}
		if mode == "permissions" {
			if p.Kind == "permissions" && strings.Contains(p.Detail, project+"/.git/fixture.txt") && strings.Contains(p.Detail, "write") {
				return "turn"
			}
			t.Errorf("unexpected scope: %+v", p)
		} else if mode == "patch" {
			if p.Kind != "file" || !strings.Contains(p.Detail, ".git/fixture.txt") || !strings.Contains(p.Detail, "hello approval") {
				t.Errorf("missing native patch: %+v", p)
			}
		} else if p.Kind != "command" || !strings.Contains(p.Detail, "printf fixture") {
			t.Errorf("missing command: %+v", p)
		}
		if mode == "activity" {
			page, err := a.ListSessions(ctx, project, session.PageOptions{Limit: 10})
			if err != nil || len(page.Sessions) != 1 || page.Sessions[0].RunStatus != "approval" {
				t.Errorf("native waiting state: %+v %v", page, err)
			}
		}
		if (mode == "accept" || mode == "activity") && p.Kind == "command" && p.Cwd == project && p.Reason == "test approval" && strings.Contains(p.Detail, "printf fixture") {
			return "accept"
		}
		if mode == "stop" && stop != nil {
			go func() { stopped <- stop(ctx) }()
			<-prompt.Done()
		}
		return "decline"
	})
	err := a.StartSession(ctx, project, "approval test", func(e session.Event) error {
		if e.Type == "turn.accepted" {
			stop = e.Stop
			sessionID = e.SessionID
		}
		if e.Type == "turn.activity" {
			if mode != "activity" || stop == nil || e.SessionID != sessionID || e.TurnID == "" || e.Activity == nil {
				t.Errorf("unexpected activity %+v", e)
			} else {
				live = append(live, *e.Activity)
			}
		}
		if strings.Contains(e.Method, "requestApproval") {
			t.Error("raw request in event stream")
		}
		return nil
	})
	if mode == "stop" {
		if err == nil || !strings.Contains(err.Error(), "interrupted") || prompts != 1 {
			t.Fatalf("stop while awaiting approval: %d prompts, %v", prompts, err)
		}
		select {
		case err := <-stopped:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return
	}
	want := 1
	if mode == "workspace" {
		want = 0
		if b, err := os.ReadFile(filepath.Join(project, "fixture.txt")); err != nil || string(b) != "fixture" {
			t.Errorf("workspace write: %q %v", b, err)
		}
	}
	if mode == "patch" {
		if _, err := os.Stat(filepath.Join(project, ".git", "fixture.txt")); !os.IsNotExist(err) {
			t.Errorf("denied patch changed protected path: %v", err)
		}
	}
	if err != nil || prompts != want || calls.Load() != 2 {
		t.Fatalf("native approval: %v, %d prompts, %d model calls", err, prompts, calls.Load())
	}
	if mode == "activity" {
		page, err := a.ReadSessionHistory(ctx, sessionID, session.PageOptions{Limit: 1, IncludeActivity: true})
		var turn struct{ Activities []session.Activity }
		if err != nil || len(page.Turns) != 1 || json.Unmarshal(page.Turns[0], &turn) != nil || len(turn.Activities) != 1 ||
			len(live) != 2 || live[0].Status != "running" || live[1].Status != "completed" || live[0].ID != live[1].ID || live[0].ID != turn.Activities[0].ID || live[0].Label != "运行命令" {
			t.Fatalf("live %+v history %+v: %v", live, turn.Activities, err)
		}
	}
}
