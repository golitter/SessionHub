package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"sessionhub/server/internal/relay"
)

func TestTargetedOperations(t *testing.T) {
	p := machines[2]
	id := qualified(p, "sessions", "a/b")
	project := qualified(p, "projects", "a/b")
	history := qualified(p, "projects", "history-demo")
	payload := `{"text":"hi","requestId":"r"}`
	for _, tt := range []struct {
		method, from, to, body string
		status                 int
		content, expect        string
	}{
		{"GET", "sessions/" + id + "/history?view=messages", "sessions/a%2Fb/history?view=messages", "", 200, `{"sessionId":"a/b","turns":[{"id":"a/b"}],"modelSeq":9007199254740993}`, `"modelSeq":9007199254740993`},
		{"POST", "sessions/" + id + "/queue", "sessions/a%2Fb/queue", payload, 202, `{"sessionId":"a/b","requestId":"r","queueId":"q"}`, `"requestId":"r"`},
		{"POST", "sessions/" + id + "/messages", "sessions/a%2Fb/messages", payload, 409, `{"code":"active_writer","requestId":"r"}`, `"requestId":"r"`},
		{"POST", "sessions/" + id + "/messages", "sessions/a%2Fb/messages", payload, 200, `{"type":"turn.accepted","sessionId":"a/b","turnId":"t"}
{"type":"codex.event","params":{"threadId":"a/b","turn":{"id":"t"}}}
`, `"threadId":"` + id + `"`},
		{"POST", "projects/" + project + "/sessions", "projects/a%2Fb/sessions", `{"text":"hi"}`, 200, `{"type":"session.created","sessionId":"a/b","cwd":"/demo"}
{"type":"turn.accepted","sessionId":"a/b","turnId":"t"}
`, `"nativeId":"a/b"`},
		{"POST", "projects/" + history + "/sessions", "projects/history-demo/sessions", `{"text":"hi"}`, 502, `{"code":"history_check_failed","error":"read failed"}`, `"code":"history_check_failed"`},
		{"POST", "projects/" + history + "/sessions", "projects/history-demo/sessions", `{"text":"hi"}`, 504, `{"code":"history_check_failed","error":"timeout"}`, `"code":"history_check_failed"`},
	} {
		t.Run(tt.to, func(t *testing.T) {
			calls := 0
			h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
				calls++
				if proxy != p.ID || agent != p.Agent || path != "/api/v1/"+tt.to || method != tt.method || string(b) != tt.body {
					t.Fatal(proxy, agent, method, path, string(b))
				}
				return result(tt.status, tt.content)
			}})
			w := call(h, tt.method, tt.from, tt.body, "browser")
			s := w.Body.String()
			if calls != 1 || w.Code != tt.status || !strings.Contains(s, tt.expect) || tt.status < 400 && !strings.Contains(s, `"sessionId":"`+id+`"`) {
				t.Fatal(w.Code, s)
			}
		})
	}
}

func TestNoFallbackAndNoReplay(t *testing.T) {
	id := qualified(machines[0], "sessions", "same")
	for _, tt := range []struct {
		err     error
		content string
		status  int
	}{
		{relay.ErrOffline, "", 503}, {io.ErrUnexpectedEOF, "", 502}, {errors.New("unavailable"), "", 502},
		{nil, `{"type":"turn.accepted","sessionId":"other"}` + "\n", 502},
		{nil, `{"type":"turn.accepted","sessionId":"same"}
{"type":"codex.event","params":{"threadId":"other","text":"wrong"}}
`, 200},
	} {
		calls := 0
		h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
			calls++
			if tt.err != nil {
				return nil, tt.err
			}
			return result(200, tt.content)
		}})
		w := call(h, "POST", "sessions/"+id+"/messages", `{"text":"hi"}`, "browser")
		if calls != 1 || w.Code != tt.status || strings.Contains(w.Body.String(), "wrong") {
			t.Fatal(w.Code, w.Body.String())
		}
		for _, bad := range []string{"sessions/same/messages", "projects/" + id + "/sessions", "sessions/" + qualified(machines[0], "projects", "same") + "/messages"} {
			if w := call(h, "POST", bad, `{"text":"hi"}`, "browser"); w.Code != 404 || calls != 1 {
				t.Error(bad, w.Code)
			}
		}
	}
}

func TestEventMustIdentifySession(t *testing.T) {
	for _, input := range []string{
		`{"type":"codex.event","params":{"turn":{"id":"t","status":"completed"}},"method":"turn/completed"}`,
		`{"type":"dsh.event","sessionId":"s","params":{"threadId":"another"}}`,
		`{"type":"session.created","sessionId":"s"}`,
	} {
		var event object
		if err := json.Unmarshal([]byte(input), &event); err != nil {
			t.Fatal(err)
		}
		native := "s"
		if rewrite(event, machines[0], &native) {
			t.Errorf("accepted inconsistent event: %s", input)
		}
	}
}
