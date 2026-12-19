package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type approvalStub struct {
	stubSessions
	run func(context.Context, string, func(session.Event) error) error
}

func (s approvalStub) SendSessionMessage(ctx context.Context, id, text string, emit func(session.Event) error) error {
	return s.run(ctx, id, emit)
}

func TestApprovalOwnership(t *testing.T) {
	for _, dsh := range []bool{false, true} {
		t.Run(fmt.Sprint("dsh=", dsh), func(t *testing.T) {
			decisions := make(chan string, 3)
			h := NewHandler(approvalStub{run: func(ctx context.Context, id string, emit func(session.Event) error) error {
				e := session.Event{Type: "turn.accepted", SessionID: id, TurnID: "t"}
				if dsh {
					e.TurnID = ""
					e.RequestID = "r"
				}
				if err := emit(e); err != nil {
					return err
				}
				other := e
				other.SessionID = "different"
				detail := session.Approval{Kind: "command", Title: "test", Detail: "echo hello"}
				decisions <- session.AskApproval(ctx, other, detail)
				decisions <- session.AskApproval(ctx, e, detail)
				if !dsh {
					detail.Kind, detail.AllowTurn = "permissions", true
				}
				decisions <- session.AskApproval(ctx, e, detail)
				return nil
			}}, "test-token")
			ts := httptest.NewServer(h)
			defer ts.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/sessions/a/messages", strings.NewReader(`{"text":"hi","approvals":true}`))
			req.Header.Set("Authorization", "Bearer test-token")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			dec := json.NewDecoder(resp.Body)
			next := func(kind string) session.Event {
				t.Helper()
				var event session.Event
				if err := dec.Decode(&event); err != nil || event.Type != kind || event.SessionID != "a" {
					t.Fatal(err, event)
				}
				return event
			}
			next("turn.accepted")
			var last string
			second := "turn"
			if dsh {
				second = "decline"
			}
			for i, want := range []string{"accept", second} {
				e := next("approval.requested")
				if e.Approval == nil || e.Approval.Detail != "echo hello" || e.Approval.TimeoutSeconds != 90 || len(e.ApprovalToken) != 64 || e.ApprovalToken == last {
					t.Fatal(e)
				}
				last = e.ApprovalToken
				act := func(sessionID, token, decision, turn, request string, want int) {
					t.Helper()
					body := fmt.Sprintf(`{"approvalToken":%q,"turnId":%q,"requestId":%q,"decision":%q}`, token, turn, request, decision)
					w := projectRequest(h, "POST", "sessions/"+sessionID+"/approval", body)
					if w.Code != want {
						t.Fatalf("%s: %d want %d, %s", decision, w.Code, want, w.Body)
					}
				}
				act("other", last, "accept", e.TurnID, e.RequestID, 409)
				act("a", strings.Repeat("0", 64), "accept", e.TurnID, e.RequestID, 409)
				act("a", last, "accept", "other", "", 409)
				act("a", last, "always", e.TurnID, e.RequestID, 400)
				if i == 0 || dsh {
					act("a", last, "turn", e.TurnID, e.RequestID, 409)
				} else {
					act("a", last, "accept", e.TurnID, e.RequestID, 409)
				}
				act("a", last, want, e.TurnID, e.RequestID, 202)
				if next("approval.resolved").ApprovalToken != last {
					t.Fatal("wrong resolved ID")
				}
				act("a", last, want, e.TurnID, e.RequestID, 409)
			}
			for _, want := range []string{"decline", "accept", second} {
				select {
				case got := <-decisions:
					if got != want {
						t.Fatal(got, want)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}

func TestApprovalAbandoned(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel", "stop", "disconnect", "decline"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "deadline" {
				var end context.CancelFunc
				ctx, end = context.WithTimeout(ctx, 50*time.Millisecond)
				defer end()
			}
			a := &api{active: map[string]bool{"a": true}, approvals: make(map[string]*pendingApproval), stops: make(map[string]*stopGrant)}
			owner := approvalOwner{"a", "t", ""}
			stopped := false
			accepted := session.Event{SessionID: "a", TurnID: "t", Stop: func(context.Context) error { stopped = true; return nil }}
			a.grantStop(&accepted)
			var input string
			result := a.requestApproval(ctx, owner, session.Approval{Title: "Test", Kind: "file", Detail: "report.md"}, func(e session.Event) error {
				if e.Type != "approval.requested" {
					return nil
				}
				input = fmt.Sprintf(`{"turnId":"t","approvalToken":%q,"decision":"accept"}`, e.ApprovalToken)
				switch mode {
				case "stop":
					w := httptest.NewRecorder()
					a.stop(w, decisionRequest("stop", fmt.Sprintf(`{"turnId":"t","stopToken":%q}`, accepted.StopToken)))
					if w.Code != 202 || !stopped {
						t.Fatal("stop did not reach adapter")
					}
				case "cancel":
					cancel()
				case "disconnect":
					return context.Canceled
				case "decline":
					w := httptest.NewRecorder()
					a.approve(w, decisionRequest("approval", strings.Replace(input, "accept", "decline", 1)))
					if w.Code != 202 {
						t.Fatal(w.Code)
					}
				}
				return nil
			})
			if input == "" || result != "decline" || len(a.approvals) != 0 {
				t.Fatalf("bad cleanup %q, pending %d", result, len(a.approvals))
			}
			w := httptest.NewRecorder()
			a.approve(w, decisionRequest("approval", input))
			if w.Code != 409 {
				t.Fatal("late decision", w.Code)
			}
		})
	}
}

func decisionRequest(action, body string) *http.Request {
	r := httptest.NewRequest("POST", "/api/v1/sessions/a/"+action, strings.NewReader(body))
	r.SetPathValue("id", "a")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestApprovalRequiresOptInAndAcceptedTurn(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		h := NewHandler(approvalStub{run: func(ctx context.Context, id string, emit func(session.Event) error) error {
			if session.ApprovalsEnabled(ctx) != optIn {
				t.Fatal("unexpected capability")
			}
			e := session.Event{SessionID: id, TurnID: "t"}
			if session.AskApproval(ctx, e, session.Approval{Title: "title", Detail: "run", Kind: "command"}) != "decline" {
				t.Fatal("unaccepted turn")
			}
			return emit(session.Event{Type: "turn.error", SessionID: id, Terminal: true})
		}}, "test-token")
		w := projectRequest(h, "POST", "sessions/a/messages", fmt.Sprintf(`{"text":"hi","approvals":%t}`, optIn))
		if w.Code != 200 || strings.Contains(w.Body.String(), "approvalToken") {
			t.Fatal(w.Code, w.Body)
		}
		if w := projectRequest(h, "POST", "sessions/a/queue", `{"text":"hi","approvals":true}`); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
}

func TestApprovalRejectsAmbiguousDecision(t *testing.T) {
	for _, fields := range []string{`"decision":"decline","decision":"accept"`, `"Decision":"accept"`, `"requestId":null,"decision":"accept"`} {
		w := httptest.NewRecorder()
		(&api{}).approve(w, decisionRequest("approval", fmt.Sprintf(`{"turnId":"t","approvalToken":%q,%s}`, strings.Repeat("a", 64), fields)))
		if w.Code != 400 {
			t.Errorf("%s returned %d", fields, w.Code)
		}
	}
}

func TestDSHStopRevokesApprovalBeforeCancellationWithoutAdvancingLog(t *testing.T) {
	p := &pendingApproval{answer: make(chan string, 1)}
	a := &api{active: map[string]bool{"a": true}, approvals: map[string]*pendingApproval{"a": p}, stops: make(map[string]*stopGrant)}
	accepted := session.Event{SessionID: "a", RequestID: "r", Stop: func(context.Context) error {
		if a.approvals["a"] != nil || len(p.answer) != 0 {
			t.Fatal("must revoke token but keep native approval waiting for session/cancel")
		}
		return nil
	}}
	a.grantStop(&accepted)
	w := httptest.NewRecorder()
	a.stop(w, decisionRequest("stop", fmt.Sprintf(`{"requestId":"r","stopToken":%q}`, accepted.StopToken)))
	if w.Code != 202 || len(p.answer) != 1 || <-p.answer != "decline" {
		t.Fatal("approval was not retired", w.Code)
	}
}
