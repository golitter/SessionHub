package dsh

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// The second model response is withheld until the native result is visible
// to the caller. Sending progress only with the terminal event cannot pass.
func TestNativeDSHActivity(t *testing.T) {
	var first atomic.Bool
	delivered := make(chan struct{})
	a, ctx := startApprovalFixture(t, "read-only", func() string {
		if first.CompareAndSwap(false, true) {
			return toolResponse("write", `{"file_path":"progress.go","content":"HIDDEN-CONTENT","sandbox_permissions":"workspace-write","justification":"fixture"}`)
		}
		select {
		case <-delivered:
		case <-time.After(12 * time.Second):
			t.Error("no progress before the final reply")
		}
		return modelResponse
	})
	var requestID, id string
	status := func(want string) {
		t.Helper()
		page, err := a.ListSessions(ctx, "", session.PageOptions{})
		if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != id || page.Sessions[0].RunStatus != want {
			t.Fatalf("expected %s: %+v %v", want, page, err)
		}
	}
	var stream []session.Activity
	sendCtx := session.WithApprovalHandler(session.WithActivity(ctx), func(_ context.Context, e session.Event, info session.Approval) string {
		if len(stream) != 1 || stream[0].Status != "running" || e.SessionID != id || e.RequestID != requestID || info.Kind != "file" || !strings.Contains(info.Detail, "progress.go") {
			t.Fatal("missing progress before native approval")
		}
		status("approval")
		return "accept"
	})
	err := a.StartSession(sendCtx, t.TempDir(), "activity fixture", func(e session.Event) error {
		switch e.Type {
		case "turn.accepted":
			requestID, id = e.RequestID, e.SessionID
		case "turn.activity":
			if requestID == "" || e.RequestID != requestID || e.SessionID != id || e.TurnID != "" || e.Activity == nil || e.Activity.Label != "修改 progress.go" {
				t.Fatalf("bad activity: %+v", e)
			}
			stream = append(stream, *e.Activity)
			if e.Activity.Status == "completed" && len(stream) == 2 {
				status("running")
				close(delivered)
			}
		}
		return nil
	})
	if err != nil || len(stream) != 2 || stream[1].Status != "completed" || stream[0].ID != stream[1].ID {
		t.Fatalf("stream=%+v err=%v", stream, err)
	}
	status("idle")
	page, err := a.ReadSessionHistory(ctx, id, session.PageOptions{IncludeActivity: true})
	if err != nil || len(page.Turns) != 1 {
		t.Fatalf("history: %v", err)
	}
	var history struct{ Activities []session.Activity }
	if err := json.Unmarshal(page.Turns[0], &history); err != nil || len(history.Activities) != 1 || history.Activities[0] != stream[1] || strings.Contains(string(page.Turns[0]), "HIDDEN-CONTENT") {
		t.Fatalf("wrong history %s", page.Turns[0])
	}
}
