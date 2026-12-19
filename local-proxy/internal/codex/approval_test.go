package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

func approvalRequest(method, extra string) message {
	return message{ID: json.RawMessage(`"native"`), Method: "item/" + method + "/requestApproval", Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"i","startedAtMs":100,` + extra + `}`)}
}

func TestWebApprovalPolicy(t *testing.T) {
	for _, tc := range []struct {
		sandbox, reviewer string
		expected          bool
	}{
		{"workspaceWrite", "user", true}, {"readOnly", "user", true},
		{"dangerFullAccess", "user", false}, {"externalSandbox", "user", false}, {"workspaceWrite", "auto_review", false},
	} {
		t.Run(tc.sandbox+"-"+tc.reviewer, func(t *testing.T) {
			project := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			ctx = session.WithApprovalHandler(ctx, func(context.Context, session.Event, session.Approval) string { return "decline" })
			a := socketAdapter(t, "", func(c *websocket.Conn, m message) error {
				switch m.Method {
				case "thread/start":
					var p map[string]string
					if json.Unmarshal(m.Params, &p) != nil || len(p) != 4 || p["cwd"] != project || p["sandbox"] != "workspace-write" || p["approvalPolicy"] != "on-request" || p["approvalsReviewer"] != "user" {
						return fmt.Errorf("unexpected web thread policy %s", m.Params)
					}
					return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(fmt.Sprintf(`{"thread":{"id":"t","cwd":%q,"status":{"type":"idle"}},"sandbox":{"type":%q},"approvalsReviewer":%q,"approvalPolicy":"on-request"}`, project, tc.sandbox, tc.reviewer))})
				case "turn/start":
					if !tc.expected {
						return fmt.Errorf("submitted despite unsafe native policy")
					}
					if err := c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(`{"turn":{"id":"u","status":"inProgress"}}`)}); err != nil {
						return err
					}
					return c.WriteJSON(message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"t","turn":{"id":"u","status":"completed"}}`)})
				}
				return fmt.Errorf("unexpected %s", m.Method)
			})
			err := a.StartSession(ctx, project, "fixture", func(e session.Event) error { return nil })
			if (err == nil) != tc.expected || ctx.Err() != nil {
				t.Fatalf("new thread policy: %v", err)
			}
		})
	}
}

func TestApprovalExactNativeScope(t *testing.T) {
	dir := t.TempDir()
	path, _ := json.Marshal(filepath.Join(dir, "a file"))
	cwd, _ := json.Marshal(dir)
	perms := `{"fileSystem":{"entries":[{"access":"write","path":{"type":"path","path":` + string(path) + `}}]},"network":{"enabled":true}}`
	m := approvalRequest("permissions", `"cwd":`+string(cwd)+`,"permissions":`+perms)
	p, ok := parseApproval(m, dir, "")
	if !ok || p.info.Kind != "permissions" || !p.info.AllowTurn || !strings.Contains(p.info.Detail, "a file") || !strings.Contains(p.info.Detail, "network") || !strings.Contains(p.info.Detail, "write") {
		t.Fatalf("missing requested scope: %+v", p.info)
	}
	var result struct {
		Scope       string
		Permissions json.RawMessage
	}
	if json.Unmarshal(p.grant("turn"), &result) != nil || result.Scope != "turn" || string(result.Permissions) != perms {
		t.Fatalf("permissions changed: %s", p.grant("turn"))
	}
	for _, decision := range []string{"accept", "acceptForSession", "decline", ""} {
		if p.grant(decision) != nil {
			t.Fatalf("granted turn for %q", decision)
		}
	}
	for _, bad := range []string{
		`{}`, `{"network":{"enabled":true},"other":true}`,
		`{"fileSystem":{"write":["/"]}}`, `{"fileSystem":{"read":["relative"]}}`,
		`{"fileSystem":{"entries":[{"access":"write","path":{"type":"special","value":{"kind":"root"}}}]}}`,
		`{"fileSystem":{"entries":[{"access":"write","path":{"type":"glob_pattern","pattern":"/**"}}]}}`,
	} {
		if _, ok := parseApproval(approvalRequest("permissions", `"cwd":`+string(cwd)+`,"permissions":`+bad), dir, ""); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestApprovalCommandAndFile(t *testing.T) {
	dir := t.TempDir()
	cmd := strings.Repeat("printf ok; ", 600) + "echo end"
	data, _ := json.Marshal(map[string]any{"command": cmd, "cwd": dir, "reason": "fixture", "proposedExecpolicyAmendment": []string{"printf"}, "commandActions": []any{}})
	m := approvalRequest("commandExecution", string(data[1:len(data)-1]))
	withChoices := approvalRequest("commandExecution", string(data[1:len(data)-1])+`,"availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{}},"cancel"]`)
	if p, ok := parseApproval(withChoices, dir, ""); !ok || string(p.grant("accept")) != `{"decision":"accept"}` {
		t.Fatal("failed to recognize native one-shot command choice")
	}
	limited := approvalRequest("commandExecution", string(data[1:len(data)-1])+`,"availableDecisions":["acceptForSession","cancel"]`)
	if _, ok := parseApproval(limited, dir, ""); ok {
		t.Fatal("ignored lack of a native one-shot choice")
	}
	p, ok := parseApproval(m, dir, "")
	if !ok || p.info.Cwd != dir || p.info.Reason != "fixture" || !strings.Contains(p.info.Detail, cmd) || p.info.AllowTurn || p.info.Kind != "command" || string(p.grant("accept")) != `{"decision":"accept"}` || p.grant("turn") != nil {
		t.Fatalf("bad command scope: %+v", p.info)
	}
	for _, extra := range []string{`"command":""`, `"command":"ok","kind":"writeStdin"`, `"command":"ok","additionalPermissions":{"network":{"enabled":true}}`, `"command":"printf ok\u202e"`, `"command":"ok","unknownPolicy":true`} {
		cwd, _ := json.Marshal(dir)
		if _, ok := parseApproval(approvalRequest("commandExecution", `"cwd":`+string(cwd)+`,`+extra), dir, ""); ok {
			t.Errorf("accepted %s", extra)
		}
	}
	file := approvalRequest("fileChange", `"reason":"change"`)
	if patchDetail(json.RawMessage(`[{"kind":{"type":"update"},"path":"a.txt"}]`)) != "" {
		t.Fatal("accepted file change without a diff")
	}
	if _, ok := parseApproval(file, dir, ""); ok {
		t.Fatal("approved unknown patch")
	}
	if _, ok := parseApproval(approvalRequest("fileChange", `"grantRoot":"/"`), dir, "diff"); ok {
		t.Fatal("approved session-wide root")
	}
	p, ok = parseApproval(file, dir, "diff")
	if !ok || p.info.Kind != "file" || !strings.Contains(p.info.Detail, "diff") || p.info.AllowTurn || string(p.grant("accept")) != `{"decision":"accept"}` {
		t.Fatal("missing one-shot file approval")
	}
}

func TestSharedApprovalOwnership(t *testing.T) {
	for _, tc := range []struct {
		mode            string
		checks, prompts int
	}{{"accept", 2, 1}, {"changed", 2, 1}, {"declinedChanged", 2, 1}, {"foreign", 1, 0}, {"resolved", 1, 1}, {"disconnect", 1, 1}, {"stop", 3, 1}} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			asked := make(chan struct{})
			var clientID string
			checks := 0
			complete := message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"t","turn":{"id":"u","status":"completed"}}`)}
			a := socketAdapter(t, "", func(c *websocket.Conn, m message) error {
				reply := func(s string) error { return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(s)}) }
				switch m.Method {
				case "thread/read", "thread/resume":
					var params map[string]any
					if json.Unmarshal(m.Params, &params) != nil || len(params) != 2 {
						return fmt.Errorf("changed resume policy: %s", m.Params)
					}
					return reply(`{"thread":{"id":"t","cwd":"/work","status":{"type":"idle"}}}`)
				case "turn/start":
					var params struct{ ClientUserMessageID string }
					if json.Unmarshal(m.Params, &params) != nil || params.ClientUserMessageID == "" {
						return fmt.Errorf("missing client id")
					}
					clientID = params.ClientUserMessageID
					if err := reply(`{"turn":{"id":"u","status":"inProgress"}}`); err != nil {
						return err
					}
					m := approvalRequest("commandExecution", `"command":"printf fixture","cwd":"/work"`)
					other := m
					other.ID = json.RawMessage("14")
					other.Params = json.RawMessage(strings.Replace(string(m.Params), `"turnId":"u"`, `"turnId":"other"`, 1))
					if err := c.WriteJSON(other); err != nil {
						return err
					}
					return c.WriteJSON(m)
				case "thread/turns/list":
					checks++
					if checks > tc.checks {
						return fmt.Errorf("extra ownership check")
					}
					if tc.mode == "foreign" || ((tc.mode == "changed" || tc.mode == "declinedChanged") && checks == 2) {
						clientID = "another"
					}
					if err := reply(fmt.Sprintf(`{"data":[{"id":"u","status":"inProgress","items":[{"type":"userMessage","clientId":%q}]}]}`, clientID)); err != nil {
						return err
					}
					if clientID == "another" {
						return c.WriteJSON(complete)
					}
					if tc.mode == "resolved" || tc.mode == "disconnect" {
						select {
						case <-asked:
						case <-ctx.Done():
							return ctx.Err()
						}
						if tc.mode == "disconnect" {
							return c.Close()
						}
						if err := c.WriteJSON(message{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"t","requestId":"native"}`)}); err != nil {
							return err
						}
						return c.WriteJSON(complete)
					}
					return nil
				case "turn/interrupt":
					if tc.mode != "stop" {
						return fmt.Errorf("unexpected stop")
					}
					if err := reply("{}"); err != nil {
						return err
					}
					return c.WriteJSON(complete)
				case "":
					if tc.mode == "stop" && string(m.Result) == `{"decision":"decline"}` {
						return nil
					}
					if tc.mode != "accept" || string(m.ID) != `"native"` || string(m.Result) != `{"decision":"accept"}` || checks != 2 {
						return fmt.Errorf("unexpected answer: %s %s", m.ID, m.Result)
					}
					return c.WriteJSON(complete)
				}
				return fmt.Errorf("unexpected method %s", m.Method)
			})
			prompts := 0
			stopResult := make(chan error, 1)
			var stop func(context.Context) error
			ctx = session.WithApprovalHandler(ctx, func(prompt context.Context, e session.Event, p session.Approval) string {
				prompts++
				if e.SessionID != "t" || e.TurnID != "u" || e.RequestID != "" || p.Kind != "command" || !strings.Contains(p.Detail, "printf fixture") {
					t.Errorf("invalid prompt: %+v %+v", e, p)
				}
				close(asked)
				if tc.mode == "declinedChanged" {
					return "decline"
				}
				if tc.mode == "stop" {
					go func() { stopResult <- stop(ctx) }()
				}
				if tc.mode == "stop" || tc.mode == "resolved" || tc.mode == "disconnect" {
					<-prompt.Done()
				}
				return "accept"
			})
			err := a.SendSessionMessage(ctx, "t", "fixture", func(e session.Event) error {
				if e.Type == "turn.accepted" {
					stop = e.Stop
				}
				if strings.Contains(e.Method, "requestApproval") {
					t.Error("raw approval leaked")
				}
				return nil
			})
			if prompts != tc.prompts || (err != nil) != (tc.mode == "disconnect") || ctx.Err() != nil {
				t.Fatalf("asked %d, err %v", prompts, err)
			}
			if tc.mode == "stop" {
				select {
				case err := <-stopResult:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}

type nativeInput struct{ bytes.Buffer }

func (*nativeInput) Close() error { return nil }

func TestApprovalRejectsChangedPatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	input := &nativeInput{}
	events := make(chan received, 1)
	s := approvalStream{client: &client{stdin: input, cancel: cancel}, stop: newInterrupt(false), threadID: "t", turnID: "u", cwd: t.TempDir(), incoming: events}
	s.trackPatch(message{Method: "item/started", Params: json.RawMessage(`{"threadId":"t","turnId":"u","item":{"id":"i","type":"fileChange","changes":[{"kind":{"type":"update","move_path":"new.txt"},"path":"old.txt","diff":"+approved"}]}}`)})
	s.trackPatch(message{Method: "item/fileChange/patchUpdated", Params: json.RawMessage(`{"threadId":"t","turnId":"foreign","itemId":"i","changes":[]}`)})
	asked := false
	promptCtx := session.WithApprovalHandler(ctx, func(prompt context.Context, _ session.Event, info session.Approval) string {
		asked = true
		if !strings.Contains(info.Detail, "old.txt") || !strings.Contains(info.Detail, "new.txt") || !strings.Contains(info.Detail, "+approved") {
			t.Errorf("missing full file change %q", info.Detail)
		}
		events <- received{message: message{Method: "item/fileChange/patchUpdated", Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"i","changes":[{"kind":{"type":"add"},"path":"other.txt","diff":"+unapproved"}]}`)}}
		<-prompt.Done()
		return "accept"
	})
	if err := s.answer(ctx, promptCtx, approvalRequest("fileChange", `"grantRoot":null`)); err != nil || !asked || !strings.Contains(input.String(), `"decision":"decline"`) || len(s.queued) != 1 {
		t.Fatalf("patch change should revoke old prompt and notify Codex: %v %s", err, input.String())
	}
}
