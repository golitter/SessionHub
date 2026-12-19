package dsh

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

func TestStopChecksDSHRunningTurn(t *testing.T) {
	const own = `{"cursor":3,"records":[{"event":{"seq":1,"type":"turn/start"}},{"event":{"seq":2,"type":"user/message","data":{"source":{"kind":"user","rpcId":"mine"},"content":[{"type":"text","text":"hello"}]}}},{"event":{"seq":3,"type":"llm/start"}}]}`
	const active = `{"cursor":3,"active":true,"running":true,"queue":[]}`
	for _, tc := range []struct {
		name, events, state string
		allow               bool
	}{
		{"own", own, active, true},
		{"queued", own, strings.Replace(active, "[]", "[{}]", 1), false},
		{"inactive", own, strings.Replace(active, "true", "false", 1), false},
		{"idle", own, strings.Replace(active, `"running":true`, `"running":false`, 1), false},
		{"moved", own, strings.Replace(active, "3", "4", 1), false},
		{"previous", strings.Replace(own, "mine", "another", 1), "", false},
		{"wrong text", strings.Replace(own, "hello", "different", 1), "", false},
		{"ended", strings.Replace(own, "llm/start", "turn/end", 1), "", false},
		{"empty new turn", strings.Replace(own, "llm/start", "turn/start", 1), "", false},
		{"ambiguous", strings.Replace(own, `"llm/start"`, `"user/message","data":{"source":{"kind":"user","rpcId":"other"}}`, 1), "", false},
		{"missing events", strings.Replace(own, `"cursor":3`, `"cursor":4`, 1), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []rpcStep{{"session/prompt", `"requestId":"mine"`, `{"accepted":true}`}, {"session/events", `"sessionId":"a"`, tc.events}}
			if tc.state != "" {
				steps = append(steps, rpcStep{"session/state", `{"sessionId":"a"}`, tc.state})
			}
			if tc.allow {
				steps = append(steps, rpcStep{"session/cancel", `{"sessionId":"a"}`, `{"accepted":true}`})
			}
			a := adapterFor(t, steps...)
			end := errors.New("finish test")
			err := a.runTurn(context.Background(), "a", t.TempDir(), "hello", "mine", turn{}, func(e session.Event) error {
				if e.Type != "turn.accepted" || e.Stop == nil {
					t.Fatal("missing stop handle")
				}
				err := e.Stop(context.Background())
				if tc.allow && err != nil || !tc.allow && !errors.Is(err, session.ErrBusy) {
					t.Fatalf("cancel result %v", err)
				}
				return end
			})
			if !errors.Is(err, end) {
				t.Fatal(err)
			}
		})
	}
}

func TestDSHStopUnavailableOnReplay(t *testing.T) {
	for _, status := range []string{"completed", "inProgress"} {
		var steps []rpcStep
		if status == "inProgress" {
			steps = []rpcStep{{"session/prompt", "", `{"accepted":true}`}}
		}
		a := adapterFor(t, steps...)
		end := errors.New("finish test")
		err := a.runTurn(context.Background(), "a", t.TempDir(), "hello", "mine", turn{ID: "past", Status: status}, func(e session.Event) error {
			if e.Stop != nil {
				t.Fatal("stop handle issued to replay")
			}
			return end
		})
		if !errors.Is(err, end) {
			t.Fatal(err)
		}
	}
}
