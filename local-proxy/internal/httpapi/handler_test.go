package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type stubSessions struct {
	list    func(string, session.PageOptions) (session.SessionPage, error)
	history func(string, session.PageOptions) (session.HistoryPage, error)
	send    func(string, string, func(session.Event) error) error
}

func (s stubSessions) ListSessions(_ context.Context, cwd string, page session.PageOptions) (session.SessionPage, error) {
	return s.list(cwd, page)
}

func (s stubSessions) ReadSessionHistory(_ context.Context, id string, page session.PageOptions) (session.HistoryPage, error) {
	return s.history(id, page)
}

func (s stubSessions) SendSessionMessage(_ context.Context, id, text string, emit func(session.Event) error) error {
	return s.send(id, text, emit)
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines    []time.Time
	flushErr     error
	flushedBytes int
}

func (w *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

func (w *deadlineRecorder) FlushError() error {
	w.Flush()
	w.flushedBytes = w.Body.Len()
	return w.flushErr
}

func messageRequest() *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/original/messages", strings.NewReader(`{"text":"继续"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer test-token")
	return request
}

func TestReadsSessionPages(t *testing.T) {
	wantPage := session.PageOptions{Limit: 2, Cursor: "cursor"}
	handler := NewHandler(stubSessions{
		list: func(cwd string, page session.PageOptions) (session.SessionPage, error) {
			if cwd != "workspace" || page != wantPage {
				t.Fatalf("unexpected list arguments: %q, %+v", cwd, page)
			}
			return session.SessionPage{Sessions: []session.Session{{ID: "original", Agent: "test"}}}, nil
		},
		history: func(id string, page session.PageOptions) (session.HistoryPage, error) {
			if id != "original" || page != wantPage {
				t.Fatalf("unexpected history arguments: %q, %+v", id, page)
			}
			return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{}}, nil
		},
	}, "test-token")
	for _, test := range []struct {
		path string
		code int
		body string
	}{
		{"/api/v1/sessions?cwd=workspace&limit=2&cursor=cursor", http.StatusOK, `{"sessions":[{"id":"original","agent":"test","title":"","cwd":"","modelProvider":"","updatedAt":0}],"nextCursor":null}`},
		{"/api/v1/sessions/original/history?limit=2&cursor=cursor", http.StatusOK, `{"sessionId":"original","turns":[],"nextCursor":null}`},
		{"/api/v1/sessions?limit=0", http.StatusBadRequest, `{"error":"limit must be a positive integer"}`},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.Header.Set("Authorization", "Bearer test-token")
		response := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		handler.ServeHTTP(response, request)
		if response.Code != test.code || strings.TrimSpace(response.Body.String()) != test.body {
			t.Errorf("%s returned %d %s", test.path, response.Code, response.Body)
		}
		if len(response.deadlines) != 1 || response.deadlines[0].IsZero() {
			t.Errorf("%s should retain a write deadline through response completion, got %v", test.path, response.deadlines)
		}
	}
}

func TestRequiresTokenAndStreamsOriginalSession(t *testing.T) {
	handler := NewHandler(stubSessions{send: func(id, text string, emit func(session.Event) error) error {
		if id != "original" || text != "继续" {
			t.Fatalf("unexpected send: %q %q", id, text)
		}
		if err := emit(session.Event{Type: "turn.accepted", SessionID: id}); err != nil {
			return err
		}
		return emit(session.Event{Type: "turn.finished", Terminal: true})
	}}, "test-token")
	request := messageRequest()
	request.Header.Del("Authorization")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request returned %d", response.Code)
	}

	stream := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	handler.ServeHTTP(stream, messageRequest())
	response = stream.ResponseRecorder
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/x-ndjson" || !response.Flushed {
		t.Fatalf("expected a flushed NDJSON response, got %+v", response)
	}
	// Progress must arrive immediately. The final line should be included
	// in the server's end-of-response write, even if CLI cleanup takes time.
	var last session.Event
	if err := json.Unmarshal(response.Body.Bytes()[stream.flushedBytes:], &last); err != nil || last.Type != "turn.finished" {
		t.Fatalf("expected only the terminal event in the final HTTP write, got %v (%v)", last, err)
	}
	decoder := json.NewDecoder(response.Body)
	var event session.Event
	if err := decoder.Decode(&event); err != nil || event.Type != "turn.accepted" || event.SessionID != "original" {
		t.Fatalf("unexpected acceptance event: %+v, %v", event, err)
	}
	if err := decoder.Decode(&event); err != nil || event.Type != "turn.finished" {
		t.Fatalf("unexpected completion event: %+v, %v", event, err)
	}
	deadlines := stream.deadlines
	if len(deadlines) != 3 || deadlines[0].IsZero() || !deadlines[1].IsZero() || deadlines[2].IsZero() {
		t.Fatalf("expected the deadline to clear between events and stay active at the end, got %v", deadlines)
	}
}

func TestTimedOutStreamReleasesSession(t *testing.T) {
	handler := NewHandler(stubSessions{send: func(id, _ string, emit func(session.Event) error) error {
		if err := emit(session.Event{Type: "turn.accepted", SessionID: id}); err != nil {
			return err
		}
		return emit(session.Event{Type: "turn.finished", Terminal: true})
	}}, "test-token")
	stream := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder(), flushErr: os.ErrDeadlineExceeded}
	handler.ServeHTTP(stream, messageRequest())
	if len(stream.deadlines) != 1 || stream.deadlines[0].IsZero() {
		t.Fatalf("expected one bounded write attempt, got deadlines %v", stream.deadlines)
	}
	if got := stream.Body.String(); got != "{\"type\":\"turn.accepted\",\"sessionId\":\"original\"}\n" {
		t.Fatalf("failed write should not be followed by an extra event, got %s", got)
	}
	retry := httptest.NewRecorder()
	handler.ServeHTTP(retry, messageRequest())
	if retry.Code != http.StatusOK || !retry.Flushed {
		t.Fatalf("same-session retry returned %d %s", retry.Code, retry.Body)
	}
}

func TestFailedStreamEmitsOneTerminalEvent(t *testing.T) {
	for _, test := range []struct {
		name         string
		adapterFinal bool
		wantTerminal string
	}{
		{"adapter reported failure", true, `{"type":"turn.finished","params":{"status":"failed"}}`},
		{"upstream disconnected", false, `{"type":"turn.error","sessionId":"original","message":"upstream disconnected"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := NewHandler(stubSessions{send: func(id, _ string, emit func(session.Event) error) error {
				if err := emit(session.Event{Type: "turn.accepted", SessionID: id}); err != nil {
					return err
				}
				if test.adapterFinal {
					if err := emit(session.Event{
						Type:     "turn.finished",
						Params:   json.RawMessage(`{"status":"failed"}`),
						Terminal: true,
					}); err != nil {
						return err
					}
				}
				return errors.New(test.name)
			}}, "test-token")
			response := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			handler.ServeHTTP(response, messageRequest())

			decoder := json.NewDecoder(response.Body)
			var accepted session.Event
			if err := decoder.Decode(&accepted); err != nil || accepted.Type != "turn.accepted" {
				t.Fatalf("unexpected acceptance event: %+v, %v", accepted, err)
			}
			var terminal json.RawMessage
			if err := decoder.Decode(&terminal); err != nil || string(terminal) != test.wantTerminal {
				t.Fatalf("unexpected terminal event: %s, %v", terminal, err)
			}
			if err := decoder.Decode(new(session.Event)); err != io.EOF {
				t.Fatalf("expected the stream to end after one terminal event, got %v", err)
			}
			if deadlines := response.deadlines; len(deadlines) == 0 || deadlines[len(deadlines)-1].IsZero() {
				t.Fatalf("expected a deadline through response completion, got %v", deadlines)
			}
		})
	}
}

type retryableSessions struct {
	stubSessions
}

func (s retryableSessions) SendSessionMessageWithID(_ context.Context, id, text, requestID string, emit func(session.Event) error) error {
	return emit(session.Event{Type: "turn.accepted", SessionID: id, RequestID: requestID, Message: text})
}

func TestRetryableSend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		adapter session.Adapter
		body    string
		status  int
	}{
		{"retry", retryableSessions{}, `{"text":"继续", "requestId":"same-id"}`, 200},
		{"empty ID", retryableSessions{}, `{"text":"继续", "requestId":" "}`, 400},
		{"unsupported", stubSessions{}, `{"text":"继续", "requestId":"same-id"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := messageRequest()
			request.Body = io.NopCloser(strings.NewReader(tc.body))
			response := httptest.NewRecorder()
			NewHandler(tc.adapter, "test-token").ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status %d, body %s", response.Code, response.Body)
			}
			if tc.status == 200 {
				var event session.Event
				if err := json.Unmarshal(response.Body.Bytes(), &event); err != nil || event.SessionID != "original" || event.RequestID != "same-id" || event.Message != "继续" {
					t.Fatalf("request identity or text lost: %v %s", err, response.Body)
				}
			}
		})
	}
}

func TestNullRequestIDDoesNotStartANewTurn(t *testing.T) {
	started := false
	handler := NewHandler(stubSessions{send: func(_, _ string, _ func(session.Event) error) error {
		started = true
		return nil
	}}, "test-token")
	request := messageRequest()
	request.Body = io.NopCloser(strings.NewReader(`{"text":"do not resend","requestId":null}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if started || response.Code != http.StatusBadRequest {
		t.Fatalf("null requestId started a new turn: %v, HTTP %d", started, response.Code)
	}
}

func TestDSHStreamErrorIdentifiesAcceptedRequest(t *testing.T) {
	handler := NewHandler(stubSessions{send: func(id, _ string, emit func(session.Event) error) error {
		if err := emit(session.Event{Type: "turn.accepted", SessionID: id, RequestID: "accepted-id"}); err != nil {
			return err
		}
		return errors.New("no reply")
	}}, "test-token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, messageRequest())
	decoder := json.NewDecoder(response.Body)
	var accepted, terminal session.Event
	if decoder.Decode(&accepted) != nil || decoder.Decode(&terminal) != nil || terminal.Type != "turn.error" || terminal.RequestID != "accepted-id" {
		t.Fatalf("missing request identity in terminal error: %+v", terminal)
	}
}
