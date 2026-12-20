package dsh

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

const activityCall = `{"event":{"type":"tool/call","seq":8,"time":1000,"data":{"callId":"secret-call","name":"bash","arguments":"{\"command\":\"git status --secret=PASSWORD\",\"description\":\"DO-NOT-SHOW\"}","activities":[{"label":"INJECT"}]}}}`
const activityResult = `{"event":{"type":"tool/result","seq":9,"time":1234,"sourceEventSeqs":[8],"data":{"message":{"toolCallId":"secret-call","isError":false,"content":[{"text":"SENSITIVE-OUTPUT"}]}}}}`
const activityReply = `{"event":{"seq":10,"type":"assistant/message","data":{"message":{"content":[{"type":"text","text":"done"}]}}}},
 {"event":{"seq":11,"type":"turn/end","data":{"reason":{"kind":"completed"}}}}`

func TestDSHActivityDeltaAndHistory(t *testing.T) {
	start := prompt + "," + activityCall
	full := start + "," + activityResult + "," + activityReply
	wait8 := rpcStep{"session/wait", `"timeoutMs":1000`, `{"reason":"timeout","state":{"cursor":8}}`}
	wait9 := rpcStep{"session/wait", `"afterSeq":8`, `{"reason":"timeout","state":{"cursor":9}}`}
	tail := events(activityResult)
	tail.arg = `"throughSeq":9`
	a := adapterFor(t, listed(t.TempDir()), events(""), accepted, wait8, events(start), wait8, wait9, tail, idle, events(full), events(full), events(full))
	var stream []session.Activity
	acceptedFirst := false
	err := a.SendSessionMessageWithID(session.WithActivity(context.Background()), "a", "继续", "retry-1", func(e session.Event) error {
		if e.Type == "turn.accepted" {
			acceptedFirst = true
		}
		if e.Type == "turn.activity" {
			if !acceptedFirst || e.SessionID != "a" || e.RequestID != "retry-1" || e.TurnID != "" || e.Activity == nil {
				t.Fatalf("wrong activity owner: %+v", e)
			}
			stream = append(stream, *e.Activity)
		}
		return nil
	})
	if err != nil || len(stream) != 2 || stream[0].Label != "运行 git" || stream[0].Status != "running" || stream[1].Status != "completed" || stream[1].DurationMS != 234 || stream[0].ID != stream[1].ID {
		t.Fatalf("activities %+v err=%v", stream, err)
	}
	for _, enabled := range []bool{true, false} {
		page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{IncludeActivity: enabled})
		if err != nil || len(page.Turns) != 1 {
			t.Fatal(err)
		}
		var view struct{ Activities []session.Activity }
		raw := page.Turns[0]
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatal(err)
		}
		if enabled && !reflect.DeepEqual(view.Activities, stream[1:]) || !enabled && strings.Contains(string(raw), "activities") {
			t.Fatalf("history %s", raw)
		}
		for _, s := range []string{"secret", "PASSWORD", "SENSITIVE", "INJECT", "DO-NOT"} {
			if strings.Contains(string(raw), s) {
				t.Fatalf("unsafe history %s", raw)
			}
		}
	}
}

func TestDSHActivityRecentOnly(t *testing.T) {
	records := prompt
	for i := 0; i < 34; i++ {
		records += fmt.Sprintf(`,{"event":{"seq":%d,"type":"tool/call","data":{"callId":"id-%d","name":"read","arguments":"{\"file_path\":\"/private/path/file%d.go\"}"}}}`, i+8, i, i)
	}
	records += `,{"event":{"seq":42,"type":"turn/end","data":{"reason":{"kind":"aborted"}}}}`
	a := adapterFor(t, events(records))
	page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{IncludeActivity: true})
	if err != nil || len(page.Turns) != 1 {
		t.Fatal(err)
	}
	var view struct{ Activities []session.Activity }
	if err := json.Unmarshal(page.Turns[0], &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Activities) != 32 || view.Activities[0].Label != "读取 file2.go" || view.Activities[31].Label != "读取 file33.go" || view.Activities[31].Status != "stopped" {
		t.Fatalf("bad history %s", page.Turns[0])
	}
}

func TestDSHListNativeRunStatus(t *testing.T) {
	list := rpcStep{"session/list", "", `{"items":[
 {"sessionId":"a","running":true},
 {"sessionId":"b","running":false},
 {"sessionId":"c"},
 {"sessionId":"d","running":true,"projections":{"kind":"sequenced","values":{"userQuestions":{"active":[{"state":"open"}]}}}},
 {"sessionId":"e","running":false,"projections":{"kind":"sequenced","values":{"inbox":{"next-turn":["queued-id"]}}}},
 {"sessionId":"f","running":true}
 ]}`}
	a := adapterFor(t, list)
	a.approving.Store("f", true)
	page, err := a.ListSessions(context.Background(), "", session.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, s := range page.Sessions {
		statuses = append(statuses, s.RunStatus)
	}
	if !reflect.DeepEqual(statuses, []string{"running", "idle", "", "waiting", "queued", "approval"}) {
		t.Fatal(statuses)
	}
}

func TestDSHActivityRedactsFreeFormData(t *testing.T) {
	for _, tc := range []struct{ name, args, kind, label string }{
		{"private_tool_123", `{"description":"secret"}`, "tool", "使用工具"},
		{"bash", `{"command":"TOKEN=VALUE /private/bin/cmd"}`, "command", "运行命令"},
		{"web_search", `{"query":"private query"}`, "search", "查阅网页"},
		{"grep", `{"pattern":"secret"}`, "search", "搜索项目"},
		{"read", `{"file_path":"https://corp.test/project/README.md"}`, "file", "读取文件"},
		{"edit", `{"file_path":"/private/server/credentials.json"}`, "file", "修改文件"},
		{"read", `{"file_path":"C:\\private\\README.md"}`, "file", "读取 README.md"},
		{"write", `{"file_path":"private\\hello world.txt","content":"secret"}`, "file", "修改文件"},
	} {
		kind, label := toolLabel(tc.name, tc.args)
		if kind != tc.kind || label != tc.label || len(label) > 160 {
			t.Errorf("got %s %q", kind, label)
		}
	}
}

func TestDSHActivityNoForeignOrReplayedEvents(t *testing.T) {
	full := prompt + "," + activityCall + "," + activityResult + "," + activityReply
	for _, name := range []string{"disabled", "replay", "other user", "next turn"} {
		t.Run(name, func(t *testing.T) {
			ctx := session.WithActivity(context.Background())
			steps := []rpcStep{listed(t.TempDir()), events(""), accepted, idle, events(full)}
			switch name {
			case "disabled":
				ctx = context.Background()
			case "replay":
				steps = []rpcStep{listed(t.TempDir()), events(full)}
			case "other user":
				steps[4] = events(strings.Replace(full, `"kind":"time-context"`, `"kind":"user","rpcId":"foreign"`, 1))
			case "next turn":
				steps[4] = events(prompt + "," + reply + `,{"event":{"seq":10,"type":"turn/start"}},{"event":{"seq":11,"type":"user/message","data":{"source":{"kind":"user","rpcId":"other"}}}},` + strings.Replace(activityCall, `"seq":8`, `"seq":12`, 1))
			}
			a := adapterFor(t, steps...)
			err := a.SendSessionMessageWithID(ctx, "a", "继续", "retry-1", func(e session.Event) error {
				if e.Type == "turn.activity" || e.Activity != nil {
					t.Fatal("leaked a foreign or replayed event")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDSHActivitiesByNativeOutcome(t *testing.T) {
	for _, tc := range []struct{ data, status string }{
		{strings.Replace(activityResult, `"isError":false`, `"isError":true`, 1), "failed"},
		{strings.Replace(activityResult, `"message":`, `"error":{"code":"ABORTED"},"message":`, 1), "stopped"},
		{strings.Replace(activityResult, `[8]`, `[4]`, 1), ""},
		{strings.Replace(activityResult, `secret-call`, `other`, 1), ""},
	} {
		newer := events(tc.data + "," + activityReply)
		newer.value = strings.Replace(newer.value, `"hasMore":false`, `"hasMore":true`, 1)
		a := adapterFor(t, newer, events(prompt+","+activityCall))
		page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{IncludeActivity: true})
		if err != nil || len(page.Turns) != 1 {
			t.Fatal(err)
		}
		var history struct{ Activities []session.Activity }
		if err := json.Unmarshal(page.Turns[0], &history); err != nil {
			t.Fatal(err)
		}
		if tc.status == "" {
			if history.Activities == nil || len(history.Activities) != 0 {
				t.Fatalf("unpaired tool result: %s", page.Turns[0])
			}
		} else if len(history.Activities) != 1 || history.Activities[0].Status != tc.status {
			t.Fatalf("got %s", page.Turns[0])
		}
	}
}
