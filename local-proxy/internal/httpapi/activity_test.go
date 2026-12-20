package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

func TestActivityStreamScope(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		h := NewHandler(approvalStub{run: func(ctx context.Context, id string, emit func(session.Event) error) error {
			if session.ActivityEnabled(ctx) != enabled {
				t.Fatal("unexpected activity capability")
			}
			act := session.Event{Type: "turn.activity", SessionID: id, TurnID: "t", Activity: &session.Activity{ID: "one", Label: "运行 git", Kind: "command", Status: "running"}}
			foreign := act
			foreign.TurnID = "foreign"
			for _, event := range []session.Event{
				act, {Type: "turn.accepted", SessionID: id, TurnID: "t"}, foreign, act,
				{Type: "codex.event", Method: "item/completed", Params: json.RawMessage(`{"item":{"type":"commandExecution","command":"secret"}}`)},
				{Type: "codex.event", Method: "item/reasoning/delta", Params: json.RawMessage(`{"delta":"secret"}`)},
				{Type: "codex.event", Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"a","delta":"partial"}`)},
				{Type: "codex.event", Method: "item/completed", Params: json.RawMessage(`{"item":{"type":"agentMessage","text":"answer","other":"secret"}}`)},
				{Type: "codex.event", Method: "turn/completed", Terminal: true, Params: json.RawMessage(`{"threadId":"a","turn":{"id":"t","status":"completed","items":["secret"]}}`)}, act,
			} {
				if err := emit(event); err != nil {
					return err
				}
			}
			return nil
		}}, "test-token")
		w := projectRequest(h, "POST", "sessions/a/messages", fmt.Sprintf(`{"text":"hi","activity":%t}`, enabled))
		data := w.Body.String()
		if w.Code != 200 || strings.Contains(data, "foreign") || strings.Contains(data, "secret") == enabled || !strings.Contains(data, "partial") || !strings.Contains(data, "answer") || !strings.Contains(data, "completed") || strings.Count(data, "turn.activity") != map[bool]int{true: 1, false: 0}[enabled] {
			t.Fatal(w.Code, data)
		}
		if w := projectRequest(h, "POST", "sessions/a/queue", `{"text":"hi","activity":true}`); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
}

func TestActivityHistoryView(t *testing.T) {
	raw := json.RawMessage(`{"id":"a","items":[],"activities":[{"id":"one","kind":"search","label":"搜索网页","status":"completed","args":"secret"},{"id":"bad","kind":"secret"}]}`)
	for _, images := range []bool{true, false} {
		page, err := messageView(session.HistoryPage{Turns: []json.RawMessage{raw, json.RawMessage(`{"activities":"secret"}`)}}, images, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(page)
		if strings.Contains(string(data), "secret") || strings.Contains(string(data), "搜索网页") == images {
			t.Fatal(string(data))
		}
	}
}
