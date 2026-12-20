package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func TestRecoveredTurnHoldsWriterWithoutKeepingHTTPConnection(t *testing.T) {
	for _, agent := range []string{"codex", "dsh"} {
		t.Run(agent, func(t *testing.T) {
			accepted := make(chan struct{})
			finish := make(chan struct{})
			decisions := make(chan string, 1)
			stub := approvalStub{stubSessions: stubSessions{history: func(id string, page session.PageOptions) (session.HistoryPage, error) {
				return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{}}, nil
			}}, run: func(ctx context.Context, id string, emit func(session.Event) error) error {
				event := session.Event{Type: "turn.accepted", SessionID: id}
				if agent == "codex" {
					event.TurnID = "turn"
				} else {
					event.RequestID = "request"
				}
				if err := emit(event); err != nil {
					return err
				}
				close(accepted)
				select {
				case <-finish:
				case <-ctx.Done():
					decisions <- "cancelled"
					return ctx.Err()
				}
				decisions <- session.AskApproval(ctx, event, session.Approval{Kind: "command", Title: "cmd", Detail: "detail"})
				return emit(session.Event{Type: "turn.error", SessionID: id, Terminal: true})
			}}
			h := NewHandler(stub, "test-token")
			parent, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			const body = `{"text":"only once","activity":true,"recovery":true,"approvals":true}`
			r := httptest.NewRequest("POST", "/api/v1/sessions/a/messages", strings.NewReader(body)).WithContext(parent)
			r.Header.Set("Authorization", "Bearer test-token")
			r.Header.Set("Content-Type", "application/json")
			ended := make(chan struct{})
			go func() { defer close(ended); h.ServeHTTP(httptest.NewRecorder(), r) }()
			select {
			case <-accepted:
			case <-time.After(2 * time.Second):
				t.Fatal("no acceptance")
			}
			disconnect()
			select {
			case <-ended:
			case <-time.After(time.Second):
				t.Fatal("HTTP owner not released")
			}
			active := func() bool {
				w := projectRequest(h, "GET", "sessions/a/history?view=messages", "")
				if w.Code != 200 {
					t.Fatal(w.Code)
				}
				return strings.Contains(w.Body.String(), "runningForMs")
			}
			if !active() {
				t.Fatal("lost task after disconnect")
			}
			if w := projectRequest(h, "POST", "sessions/a/messages", body); w.Code != 409 {
				t.Fatal("unlocked too early", w.Code)
			}
			close(finish)
			select {
			case got := <-decisions:
				if got != "decline" {
					t.Fatal(got)
				}
			case <-time.After(time.Second):
				t.Fatal("stuck approval")
			}
			until := time.Now().Add(time.Second)
			for active() {
				if time.Now().After(until) {
					t.Fatal("running marker not cleared")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestRecoveryHeartbeatAndPreAcceptanceCancellation(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		t.Run(fmt.Sprint(accepted), func(t *testing.T) {
			a := api{active: map[string]bool{"a": true}, running: make(map[string]time.Time)}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			pulse := false
			end := make(chan struct{})
			err := a.followTurn(ctx, "a", false, func(ctx context.Context, emit func(session.Event) error) error {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < time.Hour {
					return fmt.Errorf("short turn deadline")
				}
				if !accepted {
					cancel()
					<-ctx.Done()
					return ctx.Err()
				}
				if err := emit(session.Event{Type: "turn.accepted", SessionID: "a", TurnID: "t"}); err != nil {
					return err
				}
				select {
				case <-end:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}, func(e session.Event) error {
				if e.Type == "turn.heartbeat" && !pulse {
					if e.SessionID != "a" || e.TurnID != "t" || e.RequestID != "" || e.StopToken != "" {
						t.Fatal(e)
					}
					pulse = true
					close(end)
				}
				return nil
			}, time.Millisecond)
			if accepted != (err == nil) || pulse != accepted || len(a.running) > 0 {
				t.Fatal(err, pulse)
			}
		})
	}
}

func TestRecoveryDisconnectDuringApproval(t *testing.T) {
	a := api{active: map[string]bool{"a": true}, running: make(map[string]time.Time), approvals: make(map[string]*pendingApproval)}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan string, 1)
	var token string
	_ = a.followTurn(ctx, "a", true, func(work context.Context, emit func(session.Event) error) error {
		e := session.Event{Type: "turn.accepted", SessionID: "a", TurnID: "t"}
		if err := emit(e); err != nil {
			return err
		}
		result <- session.AskApproval(work, e, session.Approval{Kind: "command", Title: "cmd", Detail: "detail"})
		return nil
	}, func(e session.Event) error {
		if e.Type == "approval.requested" {
			token = e.ApprovalToken
			cancel()
		}
		return nil
	}, time.Second)
	if token == "" {
		t.Fatal("missing approval")
	}
	select {
	case decision := <-result:
		if decision != "decline" {
			t.Fatal(decision)
		}
	case <-time.After(time.Second):
		t.Fatal("prompt did not close on disconnect")
	}
	w := httptest.NewRecorder()
	a.approve(w, decisionRequest("approval", fmt.Sprintf(`{"turnId":"t","approvalToken":%q,"decision":"accept"}`, token)))
	if w.Code != 409 {
		t.Fatalf("stale approval returned %d", w.Code)
	}
}

func TestRecoveryHistoryOverlappingCompletion(t *testing.T) {
	a := &api{running: map[string]time.Time{"a": time.Now()}}
	a.adapter = stubSessions{history: func(id string, page session.PageOptions) (session.HistoryPage, error) {
		// Snapshot taken before the native reply was written. The worker
		// finishes while we are still decoding that page.
		delete(a.running, id)
		return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{}}, nil
	}}
	for _, want := range []bool{true, false} {
		r := httptest.NewRequest("GET", "/?view=messages", nil)
		r.SetPathValue("id", "a")
		w := httptest.NewRecorder()
		a.history(w, r)
		if w.Code != 200 || strings.Contains(w.Body.String(), "runningForMs") != want {
			t.Fatalf("expected running=%v, got %s", want, w.Body)
		}
	}
}
