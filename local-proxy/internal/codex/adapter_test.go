package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "app-server" && os.Getenv("SESSIONHUB_TEST_CODEX") != "" {
		if err := fakeAppServer(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeAppServer() error {
	for _, key := range []string{"SESSIONHUB_TOKEN", "SESSIONHUB_PROXY_TOKEN", "SESSIONHUB_MAIL_CONFIG"} {
		if _, inherited := os.LookupEnv(key); inherited {
			return fmt.Errorf("Codex App Server inherited %s", key)
		}
	}
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	mode := os.Getenv("SESSIONHUB_TEST_CODEX")
	wrongSession := mode == "wrong-session"
	created := false
	var init struct {
		Capabilities struct {
			Experimental bool `json:"experimentalApi"`
		} `json:"capabilities"`
	}
	for {
		var request message
		if err := decoder.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var result json.RawMessage
		if request.Method == "thread/resume" || request.Method == "turn/start" {
			var params map[string]json.RawMessage
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return err
			}
			for _, key := range []string{"model", "modelProvider", "effort", "reasoningEffort", "config"} {
				if _, ok := params[key]; ok {
					return fmt.Errorf("read-only model display must not supply %s in %s", key, request.Method)
				}
			}
		}
		switch request.Method {
		case "initialize":
			if err := json.Unmarshal(request.Params, &init); err != nil {
				return err
			}
			result = json.RawMessage(`{}`)
		case "initialized":
			continue
		case "thread/list":
			var params struct {
				session.PageOptions
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return err
			}
			if params.Cwd != os.Getenv("SESSIONHUB_TEST_CWD") || params.Limit != 2 || params.Cursor != "previous-list" {
				return fmt.Errorf("unexpected list parameters: %+v", params)
			}
			result = json.RawMessage(`{"data":[{"id":"session-a","preview":"旧会话"}],"nextCursor":"next-list"}`)
			if mode == "list-models" {
				result = json.RawMessage(`{"data":[
					{"id":"session-a","modelProvider":"local","model":"sample-a","reasoningEffort":"high"},
					{"id":"session-b","modelProvider":"local","model":null,"reasoningEffort":null}
				]}`)
			}
		case "thread/turns/list":
			var params struct {
				session.PageOptions
				ThreadID      string `json:"threadId"`
				ItemsView     string `json:"itemsView"`
				SortDirection string `json:"sortDirection"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return err
			}
			if params.Limit != 2 || params.Cursor != "previous-turn" || params.ItemsView != "full" || params.SortDirection != "desc" {
				return fmt.Errorf("unexpected history parameters: %+v", params)
			}
			switch params.ThreadID {
			case "session-a":
				result = json.RawMessage(`{"data":[{"id":"old-turn","items":[{"type":"agentMessage","text":"旧回复"}]}],"nextCursor":"next-turn"}`)
			case "empty-session":
				result = json.RawMessage(`{"data":null,"nextCursor":null}`)
			default:
				return fmt.Errorf("unexpected history session: %q", params.ThreadID)
			}
		case "thread/queue/add":
			if !strings.HasPrefix(mode, "queue") || !init.Capabilities.Experimental {
				return errors.New("unexpected queue request or missing experimental capability")
			}
			if mode == "queue-unsupported" {
				return encoder.Encode(message{ID: request.ID, Error: &rpcError{Code: -32601, Message: "Method not found"}})
			}
			var params struct {
				ThreadID string `json:"threadId"`
				ClientID string `json:"clientUserMessageId"`
				Input    []struct{ Type, Text string }
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return err
			}
			if params.ThreadID != "session-a" || params.ClientID != "draft-a" || len(params.Input) != 1 ||
				params.Input[0].Type != "text" || params.Input[0].Text != "继续" {
				return fmt.Errorf("wrong queue parameters: %+v", params)
			}
			result = json.RawMessage(`{"queuedSubmission":{"id":"queue-a","clientUserMessageId":"draft-a","input":[{"type":"text","text":"继续","text_elements":[]}]}}`)
			switch mode {
			case "queue-wrong-id":
				result = json.RawMessage(`{"queuedSubmission":{"id":"queue-b","clientUserMessageId":"draft-b","input":[{"type":"text","text":"继续"}]}}`)
			case "queue-wrong-text":
				result = json.RawMessage(`{"queuedSubmission":{"id":"queue-a","clientUserMessageId":"draft-a","input":[{"type":"text","text":"其他消息"}]}}`)
			case "queue-missing-input":
				result = json.RawMessage(`{"queuedSubmission":{"id":"queue-a","clientUserMessageId":"draft-a"}}`)
			case "queue-extra-input":
				result = json.RawMessage(`{"queuedSubmission":{"id":"queue-a","clientUserMessageId":"draft-a","input":[{"type":"text","text":"继续"},{"type":"text","text":"额外内容"}]}}`)
			}
		case "thread/start":
			var params map[string]string
			if !strings.HasPrefix(mode, "new") || created || json.Unmarshal(request.Params, &params) != nil ||
				len(params) != 1 || params["cwd"] != os.Getenv("SESSIONHUB_TEST_CWD") {
				return fmt.Errorf("unexpected start request: %s", request.Params)
			}
			created = true
			if mode == "new-wrong-directory" {
				params["cwd"] = "."
			}
			result, _ = json.Marshal(map[string]any{
				"thread": map[string]any{"id": "session-a", "cwd": params["cwd"]},
				"model":  "sample-a", "reasoningEffort": "high",
			})
		case "thread/resume":
			if strings.HasPrefix(mode, "new") {
				return errors.New("a fresh session must not be resumed")
			}
			if mode == "writer" || mode == "provider" || mode == "other-writer" {
				reason := "thread session-a already has an active writer"
				if mode == "provider" {
					reason = "model provider mismatch"
				} else if mode == "other-writer" {
					reason = "thread session-b already has an active writer"
				}
				return encoder.Encode(message{ID: request.ID, Error: &rpcError{Code: -32600, Message: reason}})
			}
			if strings.HasPrefix(mode, "queue") {
				return errors.New("queueing must not try to take over a loaded thread")
			}
			if wrongSession {
				result = json.RawMessage(`{"thread":{"id":"other-session"}}`)
			} else if mode == "resume-model" {
				result = json.RawMessage(`{"thread":{"id":"session-a","cwd":"worktree","model":"sample-b","reasoningEffort":"low"}}`)
			} else if mode == "resume-unset-effort" {
				result = json.RawMessage(`{"model":"sample-c","reasoningEffort":null,"thread":{"id":"session-a","cwd":"worktree","model":"sample-b","reasoningEffort":"low"}}`)
			} else {
				result = json.RawMessage(`{"thread":{"id":"session-a","cwd":"worktree"}}`)
			}
		case "turn/start":
			if strings.HasPrefix(mode, "new") {
				var params struct {
					ThreadID string
					Input    []struct{ Type, Text string }
				}
				if !created || json.Unmarshal(request.Params, &params) != nil || params.ThreadID != "session-a" ||
					len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != "第一条" {
					return fmt.Errorf("wrong initial turn: %s", request.Params)
				}
			}
			if mode == "late-writer" {
				return encoder.Encode(message{ID: request.ID, Error: &rpcError{Code: -32600, Message: "thread session-a already has an active writer"}})
			}
			if wrongSession {
				return errors.New("must not send to the wrong session")
			}
			approval := message{
				ID:     json.RawMessage(`"approval"`),
				Method: "item/commandExecution/requestApproval",
				Params: json.RawMessage(`{"threadId":"session-a","turnId":"turn-a","itemId":"command-a"}`),
			}
			if err := encoder.Encode(approval); err != nil {
				return err
			}
			var decision message
			if err := decoder.Decode(&decision); err != nil {
				return err
			}
			if string(decision.ID) != string(approval.ID) || string(decision.Result) != `{"decision":"decline"}` {
				return fmt.Errorf("unexpected response to approval request: %+v", decision)
			}
			for _, msg := range []message{
				{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"session-b","turnId":"turn-a","delta":"wrong session"}`)},
				{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"session-a","turnId":"old-turn","delta":"wrong turn"}`)},
				{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"session-a","turnId":"turn-a","delta":"回答"}`)},
				{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"session-a","turn":{"status":"failed"}}`)},
				{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"session-a","turn":{"id":"turn-a","status":"completed"}}`)},
			} {
				if err := encoder.Encode(msg); err != nil {
					return err
				}
			}
			result = json.RawMessage(`{"turn":{"id":"turn-a"}}`)
		default:
			return fmt.Errorf("unexpected request: %s", request.Method)
		}
		if err := encoder.Encode(message{ID: request.ID, Result: result}); err != nil {
			return err
		}
	}
}

func testAdapter(t *testing.T, mode string) Adapter {
	t.Helper()
	t.Setenv("SESSIONHUB_TEST_CODEX", mode)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Adapter{Executable: executable, Stderr: os.Stderr}
}

func TestListSessionsPassesPaginationAndWorkingDirectory(t *testing.T) {
	adapter := testAdapter(t, "list")
	cwd := t.TempDir()
	t.Setenv("SESSIONHUB_TEST_CWD", cwd)

	page, err := adapter.ListSessions(context.Background(), cwd, session.PageOptions{Limit: 2, Cursor: "previous-list"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].ID != "session-a" || page.Sessions[0].Title != "旧会话" ||
		page.NextCursor == nil || *page.NextCursor != "next-list" {
		t.Fatalf("unexpected session page: %+v", page)
	}
}

func checkModelJSON(t *testing.T, value any, model, effort string) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"model": model, "reasoningEffort": effort} {
		got, present := fields[key]
		if want == "" && present || want != "" && got != want {
			t.Errorf("unexpected %s in %s, want %q or omit when empty", key, b, want)
		}
	}
}

func TestListSessionsShowsOnlyKnownModelAndEffort(t *testing.T) {
	adapter := testAdapter(t, "list-models")
	t.Setenv("SESSIONHUB_TEST_CWD", "")
	page, err := adapter.ListSessions(context.Background(), "", session.PageOptions{Limit: 2, Cursor: "previous-list"})
	if err != nil || len(page.Sessions) != 2 {
		t.Fatalf("list: %+v %v", page, err)
	}
	checkModelJSON(t, page.Sessions[0], "sample-a", "high")
	checkModelJSON(t, page.Sessions[1], "", "")
}

func TestSendReportsResumedModelWithoutOverridingIt(t *testing.T) {
	for _, tc := range []struct{ mode, model, effort string }{
		{"resume-model", "sample-b", "low"},
		{"resume-unset-effort", "sample-c", ""},
		{"early-events", "", ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			adapter := testAdapter(t, tc.mode)
			var events []session.Event
			err := adapter.SendSessionMessage(context.Background(), "session-a", "继续", func(event session.Event) error {
				events = append(events, event)
				return nil
			})
			if err != nil || len(events) == 0 || events[0].Type != "turn.accepted" {
				t.Fatalf("resume: %+v %v", events, err)
			}
			checkModelJSON(t, events[0], tc.model, tc.effort)
		})
	}
}

func TestReadSessionHistoryPassesPaginationAndPreservesTurns(t *testing.T) {
	adapter := testAdapter(t, "history")
	options := session.PageOptions{Limit: 2, Cursor: "previous-turn"}
	page, err := adapter.ReadSessionHistory(context.Background(), "session-a", options)
	if err != nil {
		t.Fatal(err)
	}
	if page.SessionID != "session-a" || len(page.Turns) != 1 ||
		string(page.Turns[0]) != `{"id":"old-turn","items":[{"type":"agentMessage","text":"旧回复"}]}` ||
		page.NextCursor == nil || *page.NextCursor != "next-turn" {
		t.Fatalf("unexpected history page: %+v", page)
	}

	empty, err := adapter.ReadSessionHistory(context.Background(), "empty-session", options)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(empty)
	if err != nil || string(data) != `{"sessionId":"empty-session","turns":[],"nextCursor":null}` {
		t.Fatalf("unexpected empty history: %s, %v", data, err)
	}
}

func TestAppServerDoesNotInheritProxyToken(t *testing.T) {
	t.Setenv("SESSIONHUB_TOKEN", "proxy-test-token")
	t.Setenv("SESSIONHUB_PROXY_TOKEN", strings.Repeat("R", 32))
	t.Setenv("SESSIONHUB_MAIL_CONFIG", "private-notification-config")
	adapter := testAdapter(t, "initialize")
	connection, err := adapter.open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	connection.close()
}

func TestStartSessionUsesFreshThreadAndSameConnection(t *testing.T) {
	cwd := t.TempDir()
	t.Setenv("SESSIONHUB_TEST_CWD", cwd)
	for _, mode := range []string{"new", "new-wrong-directory", "new-client-gone"} {
		t.Run(mode, func(t *testing.T) {
			a := testAdapter(t, mode)
			var events []session.Event
			err := a.StartSession(context.Background(), cwd, "第一条", func(event session.Event) error {
				events = append(events, event)
				if mode == "new-client-gone" {
					return io.ErrClosedPipe
				}
				return nil
			})
			switch mode {
			case "new-wrong-directory":
				if err == nil || len(events) != 0 {
					t.Fatalf("directory mismatch: %v %+v", err, events)
				}
			case "new-client-gone":
				if !errors.Is(err, io.ErrClosedPipe) || len(events) != 1 {
					t.Fatalf("canceled: %v %+v", err, events)
				}
			default:
				if err != nil || len(events) != 4 || events[0].Type != "session.created" || events[0].Cwd != cwd || events[0].SessionID != "session-a" ||
					events[1].Type != "turn.accepted" || events[1].SessionID != events[0].SessionID || !events[3].Terminal {
					t.Fatalf("new session: %v %+v", err, events)
				}
				checkModelJSON(t, events[0], "sample-a", "high")
				checkModelJSON(t, events[1], "sample-a", "high")
			}
		})
	}
}

func TestSendSessionMessagePreservesEarlyEvents(t *testing.T) {
	adapter := testAdapter(t, "early-events")
	var events []session.Event
	err := adapter.SendSessionMessage(context.Background(), "session-a", "继续昨天的问题", func(event session.Event) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Type != "turn.accepted" || events[0].SessionID != "session-a" || events[0].Cwd != "worktree" ||
		events[1].Method != "item/agentMessage/delta" || !strings.Contains(string(events[1].Params), "回答") || events[2].Method != "turn/completed" {
		t.Fatalf("unexpected events: %+v", events)
	}
	if events[0].Terminal || events[1].Terminal || !events[2].Terminal {
		t.Fatalf("expected only the last event to be terminal: %+v", events)
	}
}

func TestSendSessionMessageRejectsDifferentSession(t *testing.T) {
	adapter := testAdapter(t, "wrong-session")
	err := adapter.SendSessionMessage(context.Background(), "session-a", "继续昨天的问题", func(session.Event) error {
		t.Fatal("must not emit events for a different session")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "different session ID") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOnlyMatchingResumeConflictIsBusy(t *testing.T) {
	for _, mode := range []string{"writer", "other-writer", "provider", "late-writer"} {
		t.Run(mode, func(t *testing.T) {
			adapter := testAdapter(t, mode)
			err := adapter.SendSessionMessage(context.Background(), "session-a", "继续", func(session.Event) error {
				t.Fatal("must not accept a rejected turn")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "-32600") || errors.Is(err, session.ErrBusy) != (mode == "writer") {
				t.Fatalf("unexpected conflict classification: %v", err)
			}
		})
	}
}

func TestQueueTargetsOriginalThreadAndChecksReceipt(t *testing.T) {
	for _, mode := range []string{"queue", "queue-wrong-id", "queue-wrong-text", "queue-missing-input", "queue-extra-input", "queue-unsupported"} {
		t.Run(mode, func(t *testing.T) {
			adapter := testAdapter(t, mode)
			id, err := adapter.QueueSessionMessage(context.Background(), "session-a", "继续", "draft-a")
			switch mode {
			case "queue":
				if err != nil || id != "queue-a" {
					t.Fatalf("queue result = %q, %v", id, err)
				}
			case "queue-wrong-id", "queue-wrong-text", "queue-missing-input", "queue-extra-input":
				if err == nil || id != "" {
					t.Fatalf("accepted another message's receipt: %q", id)
				}
			case "queue-unsupported":
				if !errors.Is(err, session.ErrQueueUnsupported) {
					t.Fatalf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestSendSessionMessageStopsBufferedEventsOnCancellation(t *testing.T) {
	adapter := testAdapter(t, "early-events")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []session.Event
	err := adapter.SendSessionMessage(ctx, "session-a", "继续昨天的问题", func(event session.Event) error {
		events = append(events, event)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(events) != 1 || events[0].Type != "turn.accepted" {
		t.Fatalf("expected cancellation after acceptance, got %v and %+v", err, events)
	}
}

func TestCallCancelsBlockedWrite(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	processCtx, stopProcess := context.WithCancel(context.Background())
	defer stopProcess()
	c := &client{stdin: writer, cancel: stopProcess}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.call(ctx, "turn/start", nil, nil, nil) }()

	// Leave the rest of the RPC unread so the write is still in progress.
	var firstByte [1]byte
	if _, err := io.ReadFull(reader, firstByte[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || processCtx.Err() == nil {
			t.Fatalf("expected cancellation of the write and process, got %v and %v", err, processCtx.Err())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled RPC did not release the blocked write")
	}
}
