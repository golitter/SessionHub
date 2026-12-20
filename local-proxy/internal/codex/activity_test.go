package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

func TestListRunStatusFromNativePage(t *testing.T) {
	a := socketAdapter(t, "", func(c *websocket.Conn, m message) error {
		if m.Method != "thread/list" {
			return fmt.Errorf("extra RPC %s", m.Method)
		}
		return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(`{"data":[
   {"id":"a","status":{"type":"active","activeFlags":[]}},
   {"id":"b","status":{"type":"active","activeFlags":["waitingOnUserInput"]}},
   {"id":"c","status":{"type":"active","activeFlags":["waitingOnUserInput","waitingOnApproval"]}},
   {"id":"d","status":{"type":"systemError"}},
   {"id":"e","status":{"type":"idle"}},
   {"id":"f","status":{"type":"notLoaded"}},
   {"id":"g","status":{"type":"future"},"runStatus":"running"},
   {"id":"h"}
  ]}`)})
	})
	page, err := a.ListSessions(context.Background(), "", session.PageOptions{})
	if err != nil || len(page.Sessions) != 8 {
		t.Fatalf("list: %+v %v", page, err)
	}
	for i, want := range []string{"running", "waiting", "approval", "failed", "idle", "", "", ""} {
		if got := page.Sessions[i].RunStatus; got != want {
			t.Errorf("%d: got %q want %q", i, got, want)
		}
	}
}

func TestActivitySafeLabels(t *testing.T) {
	for _, tc := range []struct{ item, kind, label, status string }{
		{`"type":"commandExecution","command":"/bin/bash -lc 'git diff -- secret'","aggregatedOutput":"secret","durationMs":17,"status":"completed"`, "command", "运行 git", "completed"},
		{`"type":"commandExecution","command":"secret --secret","status":"failed"`, "command", "运行命令", "failed"},
		{`"type":"commandExecution","commandActions":[{"type":"read","name":"secret","path":"/secret/README.md"}],"status":"completed"`, "file", "读取 README.md", "completed"},
		{`"type":"commandExecution","commandActions":[{"type":"read","path":"https://secret.org/main.go"}],"status":"completed"`, "file", "读取文件", "completed"},
		{`"type":"commandExecution","commandActions":[{"type":"search","query":"secret"}],"status":"inProgress"`, "search", "搜索文件", "running"},
		{`"type":"fileChange","status":"declined","changes":[{"path":"C:\\secret\\main.go","diff":"secret"}]`, "file", "修改 main.go", "stopped"},
		{`"type":"fileChange","status":"completed","changes":[{"path":"/tmp/.env.secret"}]`, "file", "修改文件", "completed"},
		{`"type":"fileChange","status":"completed","changes":[{"path":"密钥.txt"}]`, "file", "修改文件", "completed"},
		{`"type":"fileChange","status":"completed","changes":[{"path":"api_token_secret.txt"}]`, "file", "修改文件", "completed"},
		{`"type":"fileChange","status":"completed","changes":[{"path":"\u202esecret.txt"}]`, "file", "修改文件", "completed"},
		{`"type":"mcpToolCall","tool":"secret","server":"secret","arguments":{"secret":true},"status":"failed"`, "tool", "调用 MCP 工具", "failed"},
		{`"type":"dynamicToolCall","tool":"secret","status":"inProgress"`, "tool", "调用工具", "running"},
		{`"type":"collabAgentToolCall","tool":"spawnAgent","prompt":"secret","status":"interrupted"`, "tool", "启动子助手", "stopped"},
		{`"type":"webSearch","query":"secret","results":[{"url":"https://secret"}]`, "search", "搜索网页", "completed"},
		{`"type":"reasoning","summary":["secret"]`, "", "", ""},
		{`"type":"userMessage","text":"secret"`, "", "", ""},
		{`"type":"agentMessage","text":"secret"`, "", "", ""},
		{`"type":"commandExecution","source":"userShell","command":"secret","status":"completed"`, "", "", ""},
		{`"type":"unknown","label":"secret"`, "", "", ""},
	} {
		raw := json.RawMessage(`{"id":"secret",` + tc.item + `}`)
		turnStatus := "completed"
		if tc.status == "running" {
			turnStatus = "inProgress"
		}
		var item activityItem
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		got, ok := item.activity("u", "", turnStatus)
		if ok != (tc.kind != "") || got.Kind != tc.kind || got.Status != tc.status || got.Label != tc.label {
			t.Errorf("%s -> %+v", tc.item, got)
		}
		if !ok {
			continue
		}
		data, _ := json.Marshal(got)
		if got.ID == "" || len(got.ID) > 128 || len(got.Label) > 160 || strings.Contains(string(data), "secret") {
			t.Errorf("unsafe activity: %s", data)
		}
	}
}

func TestActivityStreamAndHistory(t *testing.T) {
	const item = `{"type":"commandExecution","id":"secret-id","command":"git status -- secret","status":"completed","durationMs":29,"aggregatedOutput":"secret"}`
	const started = `{"type":"commandExecution","id":"secret-id","command":"git status -- secret","status":"inProgress"}`
	const turn = `{"id":"u","status":"completed","items":[` + item + `],"activities":[{"label":"secret"}],"Activities":[{"label":"secret"}]}`
	a := socketAdapter(t, "", func(c *websocket.Conn, m message) error {
		reply := func(s string) error { return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(s)}) }
		switch m.Method {
		case "thread/read", "thread/resume":
			return reply(`{"thread":{"id":"t","status":{"type":"idle"}}}`)
		case "turn/start":
			for _, pair := range [][2]string{{"other", "u"}, {"t", "other"}, {"t", ""}, {"t", "u"}} {
				if err := c.WriteJSON(message{Method: "item/started", Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"turnId":%q,"item":%s}`, pair[0], pair[1], started))}); err != nil {
					return err
				}
			}
			if err := reply(`{"turn":{"id":"u","status":"inProgress"}}`); err != nil {
				return err
			}
			if err := c.WriteJSON(message{Method: "item/completed", Params: json.RawMessage(`{"threadId":"t","turnId":"u","item":` + item + `}`)}); err != nil {
				return err
			}
			return c.WriteJSON(message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"t","turn":` + turn + `}`)})
		case "thread/turns/list":
			if strings.Contains(strings.ToLower(string(m.Params)), "activity") {
				return fmt.Errorf("leaked client option to Codex")
			}
			return reply(`{"data":[` + turn + `],"nextCursor":"next"}`)
		}
		return fmt.Errorf("extra RPC %q", m.Method)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var activities []session.Activity
	for _, enabled := range []bool{false, true} {
		sendCtx := ctx
		if enabled {
			sendCtx = session.WithActivity(ctx)
		}
		accepted := false
		terminal := false
		err := a.SendSessionMessage(sendCtx, "t", "hello", func(e session.Event) error {
			if e.Type == "turn.accepted" {
				accepted = e.Stop != nil
			}
			if e.Type == "turn.activity" {
				if !enabled || !accepted || terminal || e.SessionID != "t" || e.TurnID != "u" || e.RequestID != "" || e.Activity == nil || len(e.Params) != 0 || e.Terminal {
					return fmt.Errorf("invalid activity %+v", e)
				}
				activities = append(activities, *e.Activity)
			}
			if e.Terminal {
				terminal = true
			}
			return nil
		})
		if err != nil || !terminal {
			t.Fatalf("send: %v terminal=%v", err, terminal)
		}
		page, err := a.ReadSessionHistory(ctx, "t", session.PageOptions{IncludeActivity: enabled})
		if err != nil || len(page.Turns) != 1 || page.NextCursor == nil || *page.NextCursor != "next" {
			t.Fatalf("history: %+v, %v", page, err)
		}
		if !enabled {
			if string(page.Turns[0]) != turn {
				t.Fatalf("changed original history %s", page.Turns[0])
			}
			continue
		}
		var history struct{ Activities []session.Activity }
		if json.Unmarshal(page.Turns[0], &history) != nil || len(history.Activities) != 1 || len(activities) != 2 || activities[0].ID != activities[1].ID || activities[0].Status != "running" || activities[1].Status != "completed" || activities[1].DurationMS != 29 || history.Activities[0] != activities[1] || strings.Contains(string(page.Turns[0]), `"Activities"`) {
			t.Fatalf("history %+v stream %+v", history, activities)
		}
	}
}

func TestActivityHistoryLimit(t *testing.T) {
	var items []string
	for i := 0; i < 38; i++ {
		items = append(items, fmt.Sprintf(`{"type":"commandExecution","id":"%d","command":"git status","durationMs":%d,"status":"completed"}`, i, i))
	}
	items = append(items, items[37], `{"type":"reasoning","id":"other"}`)
	raw := json.RawMessage(`{"id":"u","status":"completed","items":[` + strings.Join(items, ",") + `]}`)
	var turn struct{ Activities []session.Activity }
	if json.Unmarshal(withActivities(raw), &turn) != nil || len(turn.Activities) != 32 || turn.Activities[0].DurationMS != 6 || turn.Activities[31].DurationMS != 37 {
		t.Fatalf("wrong history %+v", turn)
	}
}

func TestActivityHistoryPagination(t *testing.T) {
	const raw = `{"id":"turn","items":[{"id":"call","type":"commandExecution","status":"completed","command":"git status"}]}`
	a := socketAdapter(t, "", func(c *websocket.Conn, m message) error {
		var page session.PageOptions
		if m.Method != "thread/turns/list" || json.Unmarshal(m.Params, &page) != nil || page.Cursor != "original" {
			return fmt.Errorf("unexpected page request %s", m.Params)
		}
		switch page.Limit {
		case 2:
			return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(`{"data":[` + raw + `,` + raw + `],"nextCursor":"wrong"}`)})
		case 1:
			return c.WriteJSON(message{ID: m.ID, Result: json.RawMessage(`{"data":[` + raw + `],"nextCursor":"correct"}`)})
		}
		return fmt.Errorf("unexpected limit %d", page.Limit)
	})
	ctx := context.Background()
	conn, err := a.open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.close()
	for _, budget := range []int{len(raw) - 1, 2*len(raw) + 1} {
		page, err := conn.readHistory(ctx, "t", session.PageOptions{Limit: 2, Cursor: "original", IncludeActivity: true}, budget)
		if err != nil || len(page.Turns) != 1 || page.NextCursor == nil || *page.NextCursor != "correct" || !strings.Contains(string(page.Turns[0]), "运行 git") {
			t.Fatalf("wrong page after adding activity metadata: %+v %v", page, err)
		}
	}
}
