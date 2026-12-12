package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

var subagentList = rpcStep{"session/list", "{}", `{"items":[
	{"sessionId":"a","parentSessionId":"owner","origin":"subagent"},
	{"sessionId":"fork","parentSessionId":"owner","blank":true,"cwd":"dir","projections":{"kind":"sequenced"}}
]}`}

const childAddress = `"address":{"childSessionId":"a","kind":"subagent","mode":"unknown","parentSessionId":"owner"}`

func TestSubagentListAndHistory(t *testing.T) {
	ctx := context.Background()
	a := adapterFor(t, subagentList,
		rpcStep{"session/events", childAddress, `{"records":[` + reply + `],"hasMore":true}`},
		rpcStep{"session/events", childAddress + `,"beforeSeq":8`, `{"records":[` + prompt + `]}`},
	)
	page, err := a.ListSessions(ctx, "", session.PageOptions{})
	if err != nil || len(page.Sessions) != 2 {
		t.Fatalf("unexpected list: %+v %v", page, err)
	}
	child, _ := json.Marshal(page.Sessions[0])
	fork, _ := json.Marshal(page.Sessions[1])
	if !strings.Contains(string(child), `"readOnly":true`) || strings.Contains(string(child), "owner") ||
		!strings.Contains(string(fork), `"blank":true`) || strings.Contains(string(fork), "readOnly") {
		t.Errorf("unexpected flags on child or fork: %s %s", child, fork)
	}
	history, err := a.ReadSessionHistory(ctx, "a", session.PageOptions{})
	if err != nil || history.SessionID != "a" || len(history.Turns) != 1 || !strings.Contains(string(history.Turns[0]), "新回答") {
		t.Fatalf("unexpected child history: %+v %v", history, err)
	}
}

func TestSubagentHistoryWithoutList(t *testing.T) {
	busy := rpcStep{"session/events", `"sessionId":"a"`, "session/agent-busy"}
	a := adapterFor(t, busy, subagentList,
		rpcStep{"session/events", childAddress + `,"beforeSeq":5`, events(older).value},
	)
	history, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{Cursor: "5"})
	if err != nil || len(history.Turns) != 1 || !strings.Contains(string(history.Turns[0]), "之前的回答") {
		t.Fatalf("unexpected child history: %+v %v", history, err)
	}
}

func TestMissingSubagentParentIsNotAWriterConflict(t *testing.T) {
	ctx := context.Background()
	orphan := rpcStep{"session/list", "{}", `{"items":[{"sessionId":"a","origin":"subagent"}]}`}
	a := adapterFor(t, rpcStep{"session/events", `"sessionId":"a"`, "session/agent-busy"}, orphan)
	// The first read discovers the missing parent. A subsequent read uses
	// the same relationship without trying an ordinary session address.
	for i := 0; i < 2; i++ {
		if _, err := a.ReadSessionHistory(ctx, "a", session.PageOptions{}); !errors.Is(err, session.ErrSubagentUnavailable) {
			t.Fatalf("read %d: expected unavailable subagent, got %v", i+1, err)
		}
	}
}

func TestOrdinaryForkHistoryKeepsWriterConflict(t *testing.T) {
	for _, code := range []string{"session/agent-busy", "session/writer-held"} {
		a := adapterFor(t, rpcStep{"session/events", `"sessionId":"fork"`, code}, subagentList)
		if _, err := a.ReadSessionHistory(context.Background(), "fork", session.PageOptions{}); !errors.Is(err, session.ErrBusy) {
			t.Errorf("expected to keep %s for an ordinary fork: %v", code, err)
		}
	}
}

func TestSubagentRetryKeepsItsOwnListSnapshot(t *testing.T) {
	ctx := context.Background()
	a := adapterFor(t, subagentList, rpcStep{"session/list", "{}", `{"items":[]}`})
	_, parents, err := a.summaries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Interleave another list between confirming the child and addressing
	// the retry. Its result applies only to subsequent history requests.
	if _, err := a.ListSessions(ctx, "", session.PageOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := parents.historyAddress("a"); got["parentSessionId"] != "owner" {
		t.Fatalf("lost the confirmed relationship during a list refresh: %v", got)
	}
}

func TestUnavailableSubagentHistory(t *testing.T) {
	for _, tc := range []struct {
		native string
		status int
		code   string
	}{
		{"subagent/catalog-diagnostic", http.StatusBadGateway, "subagent_unavailable"},
		{"subagent/unauthorized", http.StatusBadGateway, "subagent_unavailable"},
		{"subagent/not-found", http.StatusNotFound, ""},
	} {
		t.Run(tc.native, func(t *testing.T) {
			a := adapterFor(t, subagentList, rpcStep{"session/events", childAddress, tc.native})
			if _, err := a.ListSessions(context.Background(), "", session.PageOptions{}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/a/history", nil)
			req.Header.Set("Authorization", "Bearer sessionhub-test")
			res := httptest.NewRecorder()
			httpapi.NewHandler(a, "sessionhub-test").ServeHTTP(res, req)
			var result struct{ Code, Error string }
			if res.Code != tc.status || json.Unmarshal(res.Body.Bytes(), &result) != nil ||
				result.Code != tc.code || result.Error == "" {
				t.Errorf("unexpected response: %d %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestSubagentReadOnlyDoesNotAffectForks(t *testing.T) {
	ctx := context.Background()
	a := adapterFor(t, subagentList, subagentList)
	err := a.SendSessionMessageWithID(ctx, "a", "继续", "request", func(session.Event) error {
		t.Fatal("child message accepted")
		return nil
	})
	if !errors.Is(err, session.ErrInvalid) {
		t.Errorf("expected read-only rejection: %v", err)
	}
	if cwd, err := a.workingDirectory(ctx, "fork"); err != nil || cwd != "dir" {
		t.Fatalf("ordinary fork unavailable: %q %v", cwd, err)
	}
}
