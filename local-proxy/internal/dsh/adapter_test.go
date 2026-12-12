package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

// Exercise the actual RPC envelope without requiring a CLI or a listening socket.
type hostTransport func(*http.Request) (*http.Response, error)

func (f hostTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type rpcStep struct {
	method string
	arg    string
	value  string
}

func adapterFor(t *testing.T, steps ...rpcStep) *Adapter {
	t.Helper()
	t.Cleanup(func() {
		if len(steps) != 0 {
			t.Errorf("expected another %s", steps[0].method)
		}
	})
	client := &http.Client{Transport: hostTransport(func(req *http.Request) (*http.Response, error) {
		var rpc struct {
			ID      string `json:"rpcId"`
			Method  string
			Type    string
			Payload struct{ Args map[string]json.RawMessage }
		}
		if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
			t.Fatal(err)
		}
		if len(steps) == 0 {
			t.Fatalf("unexpected RPC %s", rpc.Method)
		}
		step := steps[0]
		steps = steps[1:]
		key := "request"
		if step.method == "session/list" {
			key = "_request"
		}
		arg := rpc.Payload.Args[key]
		if req.Method != "POST" || req.URL.Path != "/api/"+step.method || rpc.ID == "" || rpc.Type != "client-request" || rpc.Method != step.method || len(arg) == 0 {
			t.Fatalf("unexpected DSH request: %s %+v", req.URL, rpc)
		}
		if step.arg != "" && !strings.Contains(string(arg), step.arg) {
			t.Fatalf("%s got %s, want %s", step.method, arg, step.arg)
		}
		result := `{"ok":true,"value":` + step.value + `}`
		if strings.HasPrefix(step.value, "session/") || strings.HasPrefix(step.value, "subagent/") {
			result = `{"ok":false,"error":{"code":"` + step.value + `","message":"failed"}}`
		}
		data := fmt.Sprintf(`{"rpcId":%q,"result":%s}`, rpc.ID, result)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	return &Adapter{client: client, baseURL: "http://127.0.0.1:7777"}
}

func listed(cwd string) rpcStep {
	path, _ := json.Marshal(cwd)
	return rpcStep{"session/list", "{}", fmt.Sprintf(`{"items":[
		{"sessionId":"b","cwd":"other"},
		{"sessionId":"a","cwd":%s,"updatedAt":1912345678000,"projections":{"kind":"sequenced","values":{"title":"旧标题","modelSelection":{"lastUsed":{"provider":"deepseek-official"}}}}},
		{"sessionId":"c","cwd":%s}]}`, path, path)}
}

func withDirectory(original, current string) rpcStep {
	step := listed(original)
	path, _ := json.Marshal(current)
	step.value = strings.Replace(step.value, `"values":{`, `"values":{"workingDirectory":`+string(path)+",", 1)
	return step
}

func TestListUsesCurrentDirectoryAfterChange(t *testing.T) {
	original, current := t.TempDir(), t.TempDir()
	a := adapterFor(t, withDirectory(original, current), withDirectory(original, current))
	page, err := a.ListSessions(context.Background(), current, session.PageOptions{})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].Cwd != current ||
		page.Sessions[0].OriginalCwd != original || page.Sessions[0].ID != "a" {
		t.Errorf("missing session in current directory: %+v %v", page, err)
	}
	page, err = a.ListSessions(context.Background(), original, session.PageOptions{})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != "c" {
		t.Fatalf("moved session still in original directory: %+v %v", page, err)
	}
}

func TestStartSessionChecksNewDirectoryBeforeFirstPrompt(t *testing.T) {
	cwd, other := t.TempDir(), t.TempDir()
	path, _ := json.Marshal(cwd)
	create := rpcStep{"session/create", `"cwd":` + string(path), `{"sessionId":"a"}`}
	a := adapterFor(t, create, withDirectory(cwd, other))
	if err := a.StartSession(context.Background(), cwd, "第一条", func(session.Event) error { t.Fatal("incorrect directory"); return nil }); err == nil {
		t.Fatal("accepted session in an unexpected directory")
	}
	a = adapterFor(t, create, listed(cwd), rpcStep{"session/prompt", `"text":"第一条"`, `{"accepted":true}`})
	var events []session.Event
	err := a.StartSession(context.Background(), cwd, "第一条", func(event session.Event) error {
		events = append(events, event)
		if event.Type == "turn.accepted" {
			return io.ErrClosedPipe
		}
		return nil
	})
	if !errors.Is(err, io.ErrClosedPipe) || len(events) != 2 || events[0].Type != "session.created" || events[0].Cwd != cwd ||
		events[0].SessionID != "a" || events[0].RequestID == "" || events[1].RequestID != events[0].RequestID {
		t.Fatalf("unexpected first turn %v %+v", err, events)
	}
}

func TestSendUsesCurrentDirectory(t *testing.T) {
	original, current := t.TempDir(), t.TempDir()
	for _, kind := range []string{"sequenced", "cached"} {
		t.Run(kind, func(t *testing.T) {
			steps := []rpcStep{withDirectory(original, current)}
			if kind == "cached" {
				stale := listed(original)
				stale.value = strings.Replace(stale.value, "sequenced", "cached", 1)
				dir, _ := json.Marshal(current)
				steps = []rpcStep{stale, {"session/projections", `"sessionId":"a"`, `{"kind":"sequenced","values":{"workingDirectory":` + string(dir) + `}}`}}
			}
			a := adapterFor(t, append(steps, rpcStep{"session/prompt", "", `{"accepted":true}`})...)
			err := a.SendSessionMessage(context.Background(), "a", "继续", func(event session.Event) error {
				if event.Cwd != current {
					t.Errorf("receipt reported %q, want %q", event.Cwd, current)
				}
				return io.ErrClosedPipe
			})
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
		})
	}
}

func TestMissingCurrentDirectoryDoesNotSubmitInOriginal(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "removed")
	a := adapterFor(t, withDirectory(dir, current))
	err := a.SendSessionMessage(context.Background(), "a", "继续", func(session.Event) error { t.Fatal("unexpected receipt"); return nil })
	if err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("missing current directory: %v", err)
	}
}

func TestOldFormatRequiresNativeMigration(t *testing.T) {
	old := rpcStep{"session/list", "{}", `{"items":[{"sessionId":"a","formatStatus":"migration-required","projections":{"kind":"cached"}}]}`}
	a := adapterFor(t, old, old)
	page, err := a.ListSessions(context.Background(), "", session.PageOptions{})
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	data, _ := json.Marshal(page.Sessions[0])
	if !strings.Contains(string(data), `"requiresMigration":true`) {
		t.Errorf("migration status omitted: %s", data)
	}
	if _, err := a.workingDirectory(context.Background(), "a"); !errors.Is(err, session.ErrInvalid) {
		t.Errorf("expected native migration hint, got %v", err)
	}
}

func TestListOnlyReportsLastUsedModelSelection(t *testing.T) {
	a := adapterFor(t, rpcStep{"session/list", "{}", `{"items":[
		{"sessionId":"a","projections":{"kind":"sequenced","asOfSeq":42,"values":{"modelSelection":{
			"lastUsed":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"},
			"next":{"provider":"another","model":"future-model","reasoningEffort":"low"}
		}}}},
		{"sessionId":"b","projections":{"kind":"cached","asOfSeq":900,"values":{"modelSelection":{
			"lastUsed":{"provider":"custom","model":"another-model"},
			"next":{"provider":"custom","model":"another-model","reasoningEffort":"medium"}
		}}}},
		{"sessionId":"c","projections":{"kind":"sequenced","values":{"modelSelection":{
			"lastUsed":null,"next":{"provider":"another","model":"future-model","reasoningEffort":"low"}
		}}}}
	]}`})
	page, err := a.ListSessions(context.Background(), "", session.PageOptions{})
	if err != nil || len(page.Sessions) != 3 {
		t.Fatalf("list: %+v %v", page, err)
	}
	want := [][3]string{{"deepseek-official", "deepseek-flash", "high"}, {"custom", "another-model", ""}, {}}
	for i, s := range page.Sessions {
		raw, _ := json.Marshal(s)
		if i == 0 && !strings.Contains(string(raw), `"modelSeq":42`) || i != 0 && strings.Contains(string(raw), "modelSeq") {
			t.Errorf("only a sequenced model has a comparable position: %s", raw)
		}
		if got := [3]string{s.ModelProvider, s.Model, s.ReasoningEffort}; got != want[i] {
			t.Errorf("session %s model selection: got %q, want %q", s.ID, got, want[i])
		}
	}
}

func TestListFiltersBeforePagination(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "中文 workspace")
	a := adapterFor(t, listed(cwd), listed(cwd))
	page, err := a.ListSessions(context.Background(), cwd, session.PageOptions{Limit: 1})
	want := session.Session{ID: "a", Cwd: cwd, Agent: "dsh", Title: "旧标题", UpdatedAt: 1912345678, ModelProvider: "deepseek-official"}
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0] != want || page.NextCursor == nil {
		t.Fatalf("first page: %+v %v", page, err)
	}
	second, err := a.ListSessions(context.Background(), cwd, session.PageOptions{Cursor: *page.NextCursor, Limit: 1})
	if err != nil || len(second.Sessions) != 1 || second.Sessions[0].ID != "c" || second.NextCursor != nil {
		t.Fatalf("second page: %+v %v", second, err)
	}
}

const older = `{"event":{"seq":1,"type":"turn/start","data":{"turn":1}}},
	{"event":{"seq":2,"type":"user/message","data":{"source":{"kind":"user","rpcId":"old"},"content":[{"type":"text","text":"之前"}]}}},
	{"event":{"seq":3,"type":"assistant/message","data":{"message":{"content":[{"type":"text","text":"之前的回答"}]}}}},
	{"event":{"seq":4,"type":"turn/end","data":{"reason":{"kind":"completed"}}}}`
const prompt = `{"event":{"seq":5,"type":"turn/start","data":{"turn":2}}},
	{"event":{"seq":6,"type":"user/message","data":{"source":{"kind":"user","rpcId":"retry-1"},"content":[{"type":"text","text":"继续"}]}}},
	{"event":{"seq":7,"type":"user/message","data":{"source":{"kind":"time-context"},"content":[{"type":"text","text":"hidden"}]}}}`
const reply = `{"event":{"seq":8,"type":"assistant/message","data":{"message":{"content":[{"type":"thinking","text":"hidden"},{"type":"text","text":"新回答"}]}}}},
	{"event":{"seq":9,"type":"turn/end","data":{"reason":{"kind":"completed"}}}}`

func events(records string) rpcStep {
	return rpcStep{"session/events", `"sessionId":"a"`, `{"records":[` + records + `],"hasMore":false}`}
}

func getHistory(t *testing.T, a *Adapter, id, query string) map[string]json.RawMessage {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/sessions/"+id+"/history"+query, nil)
	req.Header.Set("Authorization", "Bearer sessionhub-test")
	res := httptest.NewRecorder()
	httpapi.NewHandler(a, "sessionhub-test").ServeHTTP(res, req)
	var page map[string]json.RawMessage
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil {
		t.Fatalf("history: %d %s", res.Code, res.Body.String())
	}
	return page
}

func TestHistoryLooksUpLastUsedModelOnlyForOpenedSession(t *testing.T) {
	projection := rpcStep{"session/projections", `"sessionId":"a"`, `{"kind":"sequenced","asOfSeq":43,"values":{"modelSelection":{
		"lastUsed":{"provider":"custom","model":"current","reasoningEffort":"high"},
		"next":{"provider":"other","model":"future","reasoningEffort":"low"}
	}}}`}
	a := adapterFor(t, events(older), projection)
	page := getHistory(t, a, "a", "")
	if string(page["modelSeq"]) != "43" || string(page["model"]) != `"current"` || string(page["modelProvider"]) != `"custom"` ||
		string(page["reasoningEffort"]) != `"high"` || !strings.Contains(string(page["turns"]), "之前的回答") {
		t.Fatalf("incorrect history metadata: %s", page)
	}
	for _, query := range []string{"?view=messages&limit=3", "?cursor=5"} {
		page := getHistory(t, adapterFor(t, events(older)), "a", query)
		if page["model"] != nil || !strings.Contains(string(page["turns"]), "之前的回答") {
			t.Errorf("unexpected %s response: %s", query, page)
		}
	}
	if page := getHistory(t, adapterFor(t, events("")), "a", ""); string(page["turns"]) != "[]" {
		t.Errorf("unexpected empty page: %s", page)
	}
}

func TestHistorySurvivesModelLookupTimeout(t *testing.T) {
	a := adapterFor(t, events(older))
	transport := a.client.Transport
	lookup := false
	a.client.Transport = hostTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/session/projections" {
			return transport.RoundTrip(req)
		}
		lookup = true
		if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > 2*time.Second {
			t.Fatal("model lookup should have its own short deadline")
		}
		return nil, context.DeadlineExceeded
	})
	page := getHistory(t, a, "a", "")
	if !lookup || page["model"] != nil || page["modelProvider"] != nil || page["reasoningEffort"] != nil ||
		!strings.Contains(string(page["turns"]), "之前的回答") {
		t.Fatalf("missing fallback for unavailable model metadata: %s", page)
	}
}

func TestHistoryReassemblesTurnsAcrossHostPages(t *testing.T) {
	p2 := events(older + "," + prompt)
	p2.arg = `"beforeSeq":8`
	p3 := events(older)
	p3.arg = `"beforeSeq":5`
	a := adapterFor(t, rpcStep{"session/events", `"sessionId":"a"`, `{"records":[` + reply + `],"hasMore":true}`}, p2, p3)
	page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{Limit: 1})
	if err != nil || page.NextCursor == nil || len(page.Turns) != 1 {
		t.Fatalf("no first page: %+v %v", page, err)
	}
	raw := string(page.Turns[0])
	if strings.Contains(raw, "hidden") || strings.Contains(raw, "之前") || !strings.Contains(raw, "继续") || !strings.Contains(raw, "新回答") || strings.Index(raw, "继续") > strings.Index(raw, "新回答") {
		t.Errorf("wrong turn: %s", raw)
	}
	next, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{Limit: 1, Cursor: *page.NextCursor})
	if err != nil || next.NextCursor != nil || len(next.Turns) != 1 || !strings.Contains(string(next.Turns[0]), "之前的回答") {
		t.Fatalf("wrong second page: %+v %v", next, err)
	}
}

var accepted = rpcStep{"session/prompt", `"requestId":"retry-1"`, `{"accepted":true}`}
var idle = rpcStep{"session/wait", `"sessionId":"a"`, `{"reason":"idle"}`}

func TestReplayReturnsOnlyTheRequestedTurn(t *testing.T) {
	dir := t.TempDir()
	a := adapterFor(t, listed(dir), events(older+","+prompt+","+reply))
	var emitted []session.Event
	err := a.SendSessionMessageWithID(context.Background(), "a", "之前", "old", func(e session.Event) error { emitted = append(emitted, e); return nil })
	if err != nil || len(emitted) != 3 || emitted[0].RequestID != "old" || emitted[0].Cwd != dir ||
		!strings.Contains(string(emitted[1].Params), "之前的回答") || strings.Contains(string(emitted[1].Params), "新回答") ||
		emitted[2].Method != "turn/completed" || !emitted[2].Terminal || emitted[2].TurnID != emitted[1].TurnID {
		t.Fatalf("wrong replay: %+v %v", emitted, err)
	}
}

func TestReplayRejectsChangedTextBeforeAcceptance(t *testing.T) {
	a := adapterFor(t, listed(t.TempDir()), events(older))
	err := a.SendSessionMessageWithID(context.Background(), "a", "不同正文", "old", func(session.Event) error {
		t.Fatal("accepted different text with the original request ID")
		return nil
	})
	if !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("want invalid request, got %v", err)
	}
}

func TestReadOnlyReplayDuringAnotherWrite(t *testing.T) {
	for _, tc := range []struct {
		id, text string
		want     error
	}{
		{"old", "之前", nil},
		{"old", "不同", session.ErrInvalid},
		{"retry-1", "继续", session.ErrBusy},
		{"new", "新消息", session.ErrBusy},
	} {
		t.Run(tc.id+" "+tc.text, func(t *testing.T) {
			a := adapterFor(t, listed(t.TempDir()), events(older+","+prompt))
			var emitted []session.Event
			err := a.ReplaySessionMessage(context.Background(), "a", tc.text, tc.id, func(e session.Event) error {
				emitted = append(emitted, e)
				return nil
			})
			if !errors.Is(err, tc.want) || (err != nil && len(emitted) != 0) {
				t.Fatalf("unexpected replay: %+v %v", emitted, err)
			}
			if err == nil && (len(emitted) != 3 || emitted[2].TurnID != "dsh-1" || emitted[2].Method != "turn/completed") {
				t.Fatalf("missing original result: %+v", emitted)
			}
		})
	}
}

func TestInheritedTurnIsNotAReceiptInFork(t *testing.T) {
	seed := `{"event":{"seq":0,"type":"turn/start","data":{}}},
		{"event":{"seq":1,"type":"user/message","data":{"source":{"kind":"user","rpcId":"retry-1"},"content":[{"type":"text","text":"父会话"}]}}},
		{"event":{"seq":2,"type":"assistant/message","data":{"message":{"content":[{"type":"text","text":"旧回答"}]}}}},
		{"event":{"seq":3,"type":"turn/end","data":{"reason":{"kind":"completed"}}}},
		{"event":{"seq":4,"type":"session/end-seed","data":{"inherited":true}}}`
	a := adapterFor(t, listed(t.TempDir()), events(seed), accepted, idle, events(seed+","+prompt+","+reply), events(seed+","+prompt+","+reply))
	var texts []string
	err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(event session.Event) error {
		if event.Method == "item/completed" {
			texts = append(texts, string(event.Params))
		}
		return nil
	})
	if err != nil || len(texts) != 1 || !strings.Contains(texts[0], "新回答") {
		t.Fatalf("fork reused its parent's receipt: %v %v", texts, err)
	}
	history, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{})
	if err != nil || len(history.Turns) != 2 || !strings.Contains(string(history.Turns[1]), "父会话") {
		t.Fatalf("fork must still show its parent history: %s %v", history.Turns, err)
	}
}

func TestWaitContinuesForUnfinishedRequest(t *testing.T) {
	a := adapterFor(t, listed(t.TempDir()), events(""), accepted,
		rpcStep{"session/wait", "", `{"reason":"timeout"}`}, events(prompt), idle, events(prompt+","+reply))
	var terminal session.Event
	err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error {
		terminal = e
		return nil
	})
	if err != nil || terminal.Method != "turn/completed" || terminal.TurnID != "dsh-5" {
		t.Fatalf("stopped before generation finished: %+v %v", terminal, err)
	}
}

func TestRequestedTurnCompletesBeforeSessionIsIdle(t *testing.T) {
	for _, state := range []string{"timeout", "input-required"} {
		t.Run(state, func(t *testing.T) {
			wait := rpcStep{"session/wait", "", `{"reason":"` + state + `","state":{"pendingInput":["question"]}}`}
			a := adapterFor(t, listed(t.TempDir()), events(""), accepted, wait, events(prompt+","+reply))
			var terminal session.Event
			err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error { terminal = e; return nil })
			if err != nil || !terminal.Terminal || terminal.Method != "turn/completed" || terminal.RequestID != "retry-1" {
				t.Fatalf("lost completed turn while session %s: %+v %v", state, terminal, err)
			}
		})
	}
}

func TestNoSuccessWithoutMatchingWriteBack(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name  string
		steps []rpcStep
		want  string
	}{
		{"wrong request", []rpcStep{idle, events(older)}, "user message"},
		{"different text", []rpcStep{idle, events(strings.Replace(prompt, "继续", "不同", 1) + "," + reply)}, "requestId"},
		{"pending approval", []rpcStep{{"session/wait", "", `{"reason":"input-required","state":{"pendingInput":["approval"]}}`}, events(prompt)}, "approval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := adapterFor(t, append([]rpcStep{listed(dir), events(""), accepted}, tc.steps...)...)
			var emitted []string
			err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error { emitted = append(emitted, e.Type); return nil })
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(emitted) != 1 || emitted[0] != "turn.accepted" {
				t.Fatalf("expected only acceptance, got %v %v", emitted, err)
			}
		})
	}
}

func TestCompletedTurnWithoutReplyAfterPromptIdentifiesFinishedRequest(t *testing.T) {
	records := `{"event":{"seq":1,"type":"turn/start","data":{"turn":1}}},
		{"event":{"seq":2,"type":"assistant/message","data":{"message":{"content":[{"type":"text","text":"unrelated"}]}}}},
		{"event":{"seq":3,"type":"user/message","data":{"source":{"kind":"user","rpcId":"retry-1"},"content":[{"type":"text","text":"继续"}]}}},
		{"event":{"seq":4,"type":"turn/end","data":{"reason":{"kind":"completed"}}}}`
	a := adapterFor(t, listed(t.TempDir()), events(""), accepted, idle, events(records))
	var stream []session.Event
	err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error {
		stream = append(stream, e)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "assistant reply") || len(stream) != 2 ||
		stream[0].Type != "turn.accepted" || stream[1].Type != "turn.error" || !stream[1].Terminal ||
		stream[1].RequestID != "retry-1" || stream[1].TurnID != "dsh-1" {
		t.Fatalf("expected an identified missing reply, got %v %v", stream, err)
	}
}

func TestFailedTurnWithoutErrorCodeIdentifiesTheFinishedRequest(t *testing.T) {
	for _, status := range []string{"failed", "interrupted", "error"} {
		t.Run(status, func(t *testing.T) {
			records := prompt + "," + strings.Replace(reply, "completed", status, 1)
			a := adapterFor(t, listed(t.TempDir()), events(""), accepted, idle, events(records))
			var stream []session.Event
			err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error {
				stream = append(stream, e)
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), status) || len(stream) != 2 ||
				stream[0].Type != "turn.accepted" || stream[1].Type != "turn.error" || !stream[1].Terminal ||
				stream[1].RequestID != "retry-1" || stream[1].TurnID != "dsh-5" || !strings.Contains(stream[1].Message, status) {
				t.Fatalf("expected acceptance and one identified terminal failure, got %v %v", stream, err)
			}
		})
	}
}

func TestModelFailureKeepsCodeAndRequest(t *testing.T) {
	for _, tc := range []struct{ code, hint string }{
		{"AUTH", "credentials"},
		{"INVALID_REQUEST", "request"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			records := prompt + `,{"event":{"seq":8,"type":"turn/end","data":{"reason":{"kind":"error","error":{"code":"` + tc.code + `","message":"provider diagnostic"}}}}}`
			a := adapterFor(t, listed(t.TempDir()), events(""), accepted, idle, events(records), events(records))
			var stream []session.Event
			err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(e session.Event) error {
				stream = append(stream, e)
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.code) || !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), "provider diagnostic") {
				t.Errorf("lost failure category or exposed the model response: %v", err)
			}
			if len(stream) != 2 || stream[1].Type != "turn.error" || stream[1].ErrorCode != tc.code || !stream[1].Terminal ||
				stream[1].RequestID != "retry-1" || stream[1].TurnID != "dsh-5" || !strings.Contains(stream[1].Message, tc.code) {
				t.Errorf("expected one identified terminal failure: %+v", stream)
			}
			h, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{})
			if err != nil || len(h.Turns) != 1 || !strings.Contains(string(h.Turns[0]), `"errorCode":"`+tc.code+`"`) ||
				strings.Contains(string(h.Turns[0]), "provider diagnostic") {
				t.Fatalf("unexpected history: %s %v", h.Turns, err)
			}
		})
	}
}

func TestRefusesUnavailableSessionBeforeStreaming(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []rpcStep
		kind  error
	}{
		{"not listed", []rpcStep{{"session/list", "", `{"items":[]}`}}, session.ErrNotFound},
		{"writer held", []rpcStep{listed(t.TempDir()), {"session/prompt", `"text":"继续"`, "session/writer-held"}}, session.ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := adapterFor(t, tc.steps...)
			err := a.SendSessionMessage(context.Background(), "a", "继续", func(session.Event) error { t.Fatal("unexpected event"); return nil })
			if !errors.Is(err, tc.kind) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestMissingOriginalDirectoryDoesNotSubmit(t *testing.T) {
	a := adapterFor(t, listed(filepath.Join(t.TempDir(), "missing")))
	err := a.SendSessionMessage(context.Background(), "a", "继续", func(session.Event) error { t.Fatal("unexpected receipt"); return nil })
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("missing working directory: %v", err)
	}
}

func TestInvalidCursorStopsPagination(t *testing.T) {
	a := adapterFor(t)
	_, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{Cursor: "invalid"})
	if !errors.Is(err, session.ErrInvalid) {
		t.Fatalf("expected cursor validation error, got %v", err)
	}
	b := adapterFor(t, rpcStep{"session/events", "", `{"records":[],"hasMore":true}`})
	if _, err = b.ReadSessionHistory(context.Background(), "a", session.PageOptions{}); err == nil {
		t.Fatal("missing continuation point should fail")
	}
}

func TestCanceledStreamStopsBeforeWaiting(t *testing.T) {
	a := adapterFor(t, listed(t.TempDir()), events(""), accepted)
	err := a.SendSessionMessageWithID(context.Background(), "a", "继续", "retry-1", func(session.Event) error { return io.ErrClosedPipe })
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost write error: %v", err)
	}
}
