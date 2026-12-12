package dsh

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

// Opt in with an installed DSH executable. Only the model is simulated.
// A separate home keeps all native history and settings out of the user's profile.
func TestWebHostRoundTrip(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_DSH")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_DSH to the DSH 0.2.2-rc.5 launcher for a loopback integration test")
	}
	root := t.TempDir()
	cwd := filepath.Join(root, "中文 workspace")
	current := filepath.Join(cwd, "other-tree")
	if err := os.MkdirAll(current, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("DSH_HOME", filepath.Join(root, "独立 DSH"))
	t.Setenv("DSH_TELEMETRY_DISABLED", "1")
	t.Setenv("DEEPSEEK_API_KEY", "sessionhub-local-fixture")
	t.Setenv("SESSIONHUB_TOKEN", "sessionhub-test")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// Hold the follow-up in flight until the first HTTP client disconnects.
	var calls atomic.Int32
	var changedDirectory, asked atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Messages json.RawMessage
			Tools    []struct{ Name string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if bytes.Contains(body.Messages, []byte("original-A")) {
			for _, tool := range body.Tools {
				if tool.Name == "working_directory" && changedDirectory.CompareAndSwap(false, true) {
					io.WriteString(w, toolResponse("working_directory", `{"cd":"other-tree"}`))
					return
				}
			}
		}
		if bytes.Contains(body.Messages, []byte("pending-question")) {
			if asked.CompareAndSwap(false, true) {
				io.WriteString(w, toolResponse("ask_user_question", `{"questions":[{"id":"choice","question":"Which fixture?"}]}`))
			} else {
				io.WriteString(w, modelResponse)
			}
			return
		}
		if bytes.Contains(body.Messages, []byte("retry-marker")) {
			if !bytes.Contains(body.Messages, []byte("original-A")) || bytes.Contains(body.Messages, []byte("original-B")) {
				t.Error("model received wrong conversation context")
			}
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
			}
		}
		io.WriteString(w, modelResponse)
	}))
	t.Cleanup(model.Close)
	t.Setenv("DEEPSEEK_BASE_URL", model.URL)
	open := func() *Adapter {
		t.Helper()
		a, err := Start(ctx, exe)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return a
	}
	history := func(a *Adapter, id string) session.HistoryPage {
		t.Helper()
		page, err := a.ReadSessionHistory(ctx, id, session.PageOptions{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	discard := func(session.Event) error { return nil }
	seed := open()
	projects, err := httpapi.ConfigureProjects("dsh", []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewHandlerWithMailLogin(seed, "sessionhub-test", nil, projects...)
	create := func(text string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text})
		req := httptest.NewRequest("POST", "/api/v1/projects/"+projects[0].ID+"/sessions", bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sessionhub-test")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		var created, accepted session.Event
		dec := json.NewDecoder(bytes.NewReader(res.Body.Bytes()))
		if res.Code != 200 || dec.Decode(&created) != nil || dec.Decode(&accepted) != nil ||
			created.Type != "session.created" || created.SessionID == "" || created.Cwd != projects[0].Cwd ||
			accepted.Type != "turn.accepted" || accepted.SessionID != created.SessionID ||
			!strings.Contains(res.Body.String(), `"method":"turn/completed"`) {
			t.Fatalf("create: %d %s", res.Code, res.Body.String())
		}
		return created.SessionID
	}
	a, b := create("original-A"), create("original-B")
	if a == b {
		t.Fatal("expected two separate conversations")
	}
	beforeB := history(seed, b)
	if len(beforeB.Turns) != 1 || !bytes.Contains(beforeB.Turns[0], []byte("original-B")) {
		t.Fatal("missing baseline for the control session")
	}
	host := open()
	page, err := host.ListSessions(ctx, "", session.PageOptions{Limit: 2})
	if err != nil || len(page.Sessions) != 2 || page.NextCursor != nil {
		t.Fatalf("session list: %+v %v", page, err)
	}
	old := history(host, a)
	if len(old.Turns) != 1 || !bytes.Contains(old.Turns[0], []byte("original-A")) {
		t.Fatalf("cannot read original conversation: %+v", old)
	}
	var initial turn
	if err := json.Unmarshal(old.Turns[0], &initial); err != nil || len(initial.Items) == 0 || initial.Items[0].RequestID == "" {
		t.Fatalf("missing original receipt: %s %v", old.Turns[0], err)
	}

	server := httptest.NewServer(httpapi.NewHandler(host, "sessionhub-test"))
	t.Cleanup(server.Close)
	post := func(ctx context.Context, text, requestID string) *http.Response {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{"text": text, "requestId": requestID})
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/v1/sessions/"+a+"/messages", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sessionhub-test")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	send := func() *http.Response { return post(ctx, "retry-marker", "same-request") }
	conflict := send()
	body, _ := io.ReadAll(conflict.Body)
	conflict.Body.Close()
	if conflict.StatusCode != 409 || !bytes.Contains(body, []byte("session/writer-held")) {
		t.Fatalf("writer lock: %d %s", conflict.StatusCode, body)
	}
	seed.Close()
	first := send()
	defer first.Body.Close()
	var accepted session.Event
	if err := json.NewDecoder(first.Body).Decode(&accepted); err != nil || accepted.Type != "turn.accepted" || accepted.RequestID != "same-request" || accepted.Cwd != current {
		t.Fatalf("missing receipt: %+v %v", accepted, err)
	}
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("prompt never reached the model")
	}
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	replay := post(short, "original-A", initial.Items[0].RequestID)
	raw, err := io.ReadAll(replay.Body)
	replay.Body.Close()
	if err != nil || replay.StatusCode != 200 || !bytes.Contains(raw, []byte(`"method":"turn/completed"`)) ||
		!bytes.Contains(raw, []byte(`"turnId":"`+initial.ID+`"`)) {
		t.Errorf("old reply blocked by an active HTTP stream: %d %s %v", replay.StatusCode, raw, err)
	}
	busy := post(short, "new message", "another-request")
	busy.Body.Close()
	if busy.StatusCode != 409 {
		t.Errorf("new write was not excluded: %d", busy.StatusCode)
	}
	first.Body.Close()
	close(release)
	// The canceled handler may still hold the in-process reservation.
	for {
		res := send()
		raw, err := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode == 409 && ctx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if err != nil || res.StatusCode != 200 || !bytes.Contains(raw, []byte(`"method":"turn/completed"`)) || !bytes.Contains(raw, []byte("fixture reply")) {
			t.Fatalf("retry: %d %s %v", res.StatusCode, raw, err)
		}
		break
	}
	server.Close()
	host.Close()

	reopened := open()
	moved, err := reopened.ListSessions(ctx, current, session.PageOptions{Limit: 2})
	if err != nil || len(moved.Sessions) != 1 || moved.Sessions[0].ID != a ||
		moved.Sessions[0].Cwd != current || moved.Sessions[0].OriginalCwd != cwd {
		t.Fatalf("directory change lost after restart: %+v %v", moved, err)
	}
	opened := getHistory(t, reopened, a, "")
	if len(opened["model"]) <= 2 || len(opened["modelProvider"]) <= 2 || len(opened["modelSeq"]) == 0 {
		t.Errorf("missing last used model in opened session: %s", opened)
	}
	t.Logf("opened session after restart: provider=%s model=%s effort=%s", opened["modelProvider"], opened["model"], opened["reasoningEffort"])
	if err := reopened.SendSessionMessageWithID(ctx, a, "retry-marker", "same-request", discard); err != nil {
		t.Fatal(err)
	}
	after := history(reopened, a)
	if len(after.Turns) != 2 || !bytes.Contains(after.Turns[0], []byte("retry-marker")) ||
		!bytes.Contains(after.Turns[1], []byte("original-A")) || calls.Load() != 1 {
		t.Fatalf("wrong write-back: %d calls, %s", calls.Load(), after.Turns)
	}
	if !reflect.DeepEqual(beforeB, history(reopened, b)) {
		t.Fatal("other conversation changed")
	}

	t.Run("replay while a later turn awaits input", func(t *testing.T) {
		err := reopened.SendSessionMessageWithID(ctx, a, "pending-question", "later", discard)
		if err == nil || !strings.Contains(err.Error(), "input-required: question") {
			t.Fatalf("expected DSH to wait for user input, got %v", err)
		}
		var original turn
		if err := json.Unmarshal(after.Turns[0], &original); err != nil {
			t.Fatal(err)
		}
		handler := httpapi.NewHandler(reopened, "sessionhub-test")
		req := httptest.NewRequest("POST", "/api/v1/sessions/"+a+"/messages", strings.NewReader(`{"text":"retry-marker","requestId":"same-request"}`)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sessionhub-test")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		var stream []session.Event
		decoder := json.NewDecoder(response.Body)
		for {
			var event session.Event
			if err := decoder.Decode(&event); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			stream = append(stream, event)
		}
		if response.Code != 200 || len(stream) != 3 || stream[0].Type != "turn.accepted" ||
			stream[1].TurnID != original.ID || !bytes.Contains(stream[1].Params, []byte("fixture reply")) ||
			stream[2].Method != "turn/completed" || stream[2].RequestID != "same-request" || stream[2].TurnID != original.ID {
			t.Fatalf("completed request picked up another turn's state: HTTP %d %+v", response.Code, stream)
		}
		h := history(reopened, a)
		if len(h.Turns) != 3 || !bytes.Equal(h.Turns[1], after.Turns[0]) || !bytes.Contains(h.Turns[0], []byte("inProgress")) {
			t.Fatalf("replaying a completed turn changed history: %s", h.Turns)
		}
	})
}

func toolResponse(name, arguments string) string {
	input, _ := json.Marshal(arguments)
	return strings.NewReplacer(
		`"content_block":{"type":"text","text":""}`, `"content_block":{"type":"tool_use","id":"call_fixture","name":"`+name+`","input":{}}`,
		`"delta":{"type":"text_delta","text":"fixture reply"}`, `"delta":{"type":"input_json_delta","partial_json":`+string(input)+`}`,
		`"stop_reason":"end_turn"`, `"stop_reason":"tool_use"`,
	).Replace(modelResponse)
}

const modelResponse = `event: message_start
data: {"type":"message_start","message":{"id":"msg_fixture","type":"message","role":"assistant","model":"deepseek-flash","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fixture reply"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":9}}

event: message_stop
data: {"type":"message_stop"}

`
