package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

func listedWithPermission(cwd, preset string) rpcStep {
	step := listed(cwd)
	step.value = strings.Replace(step.value, `"values":{`, `"values":{"permissions":{"currentValue":"`+preset+`"},`, 1)
	return step
}

func TestDSHApprovalRequiresNativeAskingPreset(t *testing.T) {
	for _, preset := range []string{"danger-full-access", "auto", "custom", ""} {
		t.Run(preset, func(t *testing.T) {
			a := adapterFor(t, listedWithPermission(t.TempDir(), preset))
			ctx := session.WithApprovalHandler(context.Background(), func(context.Context, session.Event, session.Approval) string {
				t.Fatal("unexpected approval")
				return "decline"
			})
			err := a.SendSessionMessage(ctx, "a", "continue", func(session.Event) error { return nil })
			if !errors.Is(err, session.ErrInvalid) {
				t.Fatalf("submitted with unverified DSH permissions %q: %v", preset, err)
			}
		})
	}
}

func TestApprovalRequiresOwnedOutstandingToolCall(t *testing.T) {
	const head = `{"cursor":9,"records":[` + prompt + `,
		{"event":{"seq":8,"type":"tool/call","data":{"callId":"tool1","name":"bash","arguments":"{\"command\":\"pwd\",\"sandbox_permissions\":\"workspace-write\",\"justification\":\"fixture\"}"}}},
		{"event":{"seq":9,"type":"approval/asked","data":{"id":"audit","callId":"tool1","toolName":"bash","reason":"escalate sandbox to workspace-write: fixture"}}}`
	const active = `{"cursor":9,"active":true,"running":true,"queue":[],"pendingInput":["approval"]}`
	appendEvent := func(event string) string {
		return strings.Replace(head, `"cursor":9`, `"cursor":10`, 1) + `,{"event":{"seq":10,` + event + `}}`
	}
	ev := remoteEvent{EventID: "delivery", AgentID: "a"}
	ev.Request.CallID, ev.Request.ToolName, ev.Request.Reason = "tool1", "bash", "escalate sandbox to workspace-write: fixture"
	for _, tc := range []struct {
		name, log, state, after string
		allow                   bool
	}{
		{"original", head, active, active, true},
		{"other request", strings.Replace(head, "retry-1", "other", 1), "", "", false},
		{"changed text", strings.Replace(head, "继续", "different", 1), "", "", false},
		{"other tool", strings.Replace(head, "bash", "write", 1), "", "", false},
		{"other call", strings.Replace(head, "tool1", "tool2", 1), "", "", false},
		{"different reason", strings.Replace(head, ": fixture", ": changed", 1), "", "", false},
		{"answered", appendEvent(`"type":"approval/decided","data":{"id":"audit","outcome":"rejected"}`), "", "", false},
		{"finished tool", appendEvent(`"type":"tool/result","data":{"message":{"toolCallId":"tool1"}}`), "", "", false},
		{"queued", head, strings.Replace(active, "[]", "[{}]", 1), "", false},
		{"not pending", head, strings.Replace(active, "approval", "question", 1), "", false},
		{"changed during approval", head, active, strings.Replace(active, "9", "10", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []rpcStep{{"session/events", `"sessionId":"a"`, tc.log + `]}`}}
			if tc.state != "" {
				steps = append(steps, rpcStep{"session/state", "", tc.state})
			}
			if tc.after != "" {
				steps = append(steps, listedWithPermission(t.TempDir(), "read-only"), rpcStep{"session/state", "", tc.after})
			}
			a := adapterFor(t, steps...)
			shown := false
			ctx := session.WithApprovalHandler(context.Background(), func(_ context.Context, owner session.Event, info session.Approval) string {
				if owner.RequestID != "retry-1" || owner.SessionID != "a" || info.AllowTurn || !strings.Contains(info.Detail, "pwd") {
					t.Fatalf("wrong approval: %+v %+v", owner, info)
				}
				shown = true
				return "accept"
			})
			allow, err := a.decideApproval(ctx, ev, "retry-1", "继续")
			if (tc.after != "") != shown || allow != tc.allow || (tc.after == "" && !errors.Is(err, session.ErrBusy)) {
				t.Fatalf("shown=%t allow=%t err=%v", shown, allow, err)
			}
		})
	}
}

func TestDSHApprovalShowsCompleteOperation(t *testing.T) {
	command := "printf " + strings.Repeat("x", 8192) + " && pwd"
	for _, tc := range []struct{ name, tool, mode, reason, kind string }{
		{"bash", "bash", "workspace-write", "fixture", "command"},
		{"Windows", "pwsh", "danger-full-access", "fixture", "command"},
		{"edit", "edit", "workspace-write", "fixture", "file"},
		{"unknown tool", "other", "workspace-write", "fixture", ""},
		{"unknown mode", "bash", "unrestricted", "fixture", ""},
		{"different justification", "bash", "workspace-write", "changed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := json.Marshal(map[string]string{"command": command, "workdir": "folder", "file_path": "project/中文文件", "old_string": "before", "new_string": "after", "sandbox_permissions": tc.mode, "justification": "fixture"})
			audit := approvalAudit{args: string(data)}
			audit.event.Request.ToolName = tc.tool
			audit.event.Request.Reason = "escalate sandbox to " + tc.mode + ": " + tc.reason
			info, ok := audit.describe(t.TempDir())
			if ok != (tc.kind != "") || info.AllowTurn || info.Kind != tc.kind {
				t.Fatalf("kind=%q ok=%t", info.Kind, ok)
			}
			if ok {
				for _, value := range []string{command, "folder", "project/中文文件", "before", "after", tc.mode} {
					if !strings.Contains(info.Detail, value) {
						t.Fatal("missing or truncated argument")
					}
				}
			}
		})
	}
}

func TestDSHApprovalNeverTransferredToReplay(t *testing.T) {
	wait := rpcStep{"session/wait", "", `{"reason":"input-required","state":{"pendingInput":["approval"]}}`}
	a := adapterFor(t, listedWithPermission(t.TempDir(), "workspace-write"), events(prompt), accepted, wait, events(prompt))
	ctx := session.WithApprovalHandler(context.Background(), func(context.Context, session.Event, session.Approval) string {
		t.Fatal("authorized replay")
		return "accept"
	})
	err := a.SendSessionMessageWithID(ctx, "a", "继续", "retry-1", func(session.Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "input-required: approval") {
		t.Fatal(err)
	}
}
