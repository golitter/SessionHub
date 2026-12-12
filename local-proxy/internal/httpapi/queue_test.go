package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

type queueSessions struct {
	stubSessions
	add func(string, string, string) (string, error)
}

func (s queueSessions) QueueSessionMessage(_ context.Context, id, text, requestID string) (string, error) {
	return s.add(id, text, requestID)
}

func queueRequest(h http.Handler, id, text, requestID string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"text": text, "requestId": requestID})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+id+"/queue", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func writerOffer(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, messageRequest())
	var result struct{ Code, RequestID string }
	if rec.Code != http.StatusConflict || json.Unmarshal(rec.Body.Bytes(), &result) != nil ||
		result.Code != "active_writer" || result.RequestID == "" {
		t.Fatalf("expected an explicit queue option, got HTTP %d %s", rec.Code, rec.Body)
	}
	return result.RequestID
}

func TestQueueRequiresConfirmationOfSameMessageOnce(t *testing.T) {
	var calls int
	var issued string
	h := NewHandler(queueSessions{
		stubSessions: stubSessions{send: func(string, string, func(session.Event) error) error {
			return session.ErrActiveWriter
		}},
		add: func(id, text, requestID string) (string, error) {
			calls++
			if id != "original" || text != "继续" || requestID != issued {
				t.Fatalf("unexpected queued message for %q, %q, %q", id, text, requestID)
			}
			return "native-id", nil
		},
	}, "test-token")
	issued = writerOffer(t, h)
	if calls != 0 {
		t.Fatal("the initial send queued a message without confirmation")
	}
	for _, rec := range []*httptest.ResponseRecorder{
		queueRequest(h, "other", "继续", issued),
		queueRequest(h, "original", "换个问题", issued),
		queueRequest(h, "original", "继续", "unknown-id"),
	} {
		if rec.Code != http.StatusConflict {
			t.Fatalf("mismatched confirmation returned HTTP %d", rec.Code)
		}
	}
	rec := queueRequest(h, "original", "继续", issued)
	var receipt struct{ SessionID, RequestID, QueueID string }
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil ||
		receipt.SessionID != "original" || receipt.RequestID != issued || receipt.QueueID != "native-id" {
		t.Fatalf("unexpected receipt HTTP %d %s", rec.Code, rec.Body)
	}
	replay := queueRequest(h, "original", "继续", issued)
	if replay.Code != http.StatusConflict || calls != 1 {
		t.Fatalf("reused confirmation got %d after %d queue writes", replay.Code, calls)
	}
}

func TestQueueDoesNotRetryAnUncertainSubmission(t *testing.T) {
	calls := 0
	h := NewHandler(queueSessions{
		stubSessions: stubSessions{send: func(string, string, func(session.Event) error) error {
			return session.ErrActiveWriter
		}},
		add: func(string, string, string) (string, error) {
			calls++
			return "", errors.New("lost queue response")
		},
	}, "test-token")
	issued := writerOffer(t, h)
	if got := queueRequest(h, "original", "继续", issued); got.Code != http.StatusBadGateway {
		t.Fatalf("unconfirmed submission got HTTP %d", got.Code)
	}
	if got := queueRequest(h, "original", "继续", issued); got.Code != http.StatusConflict || calls != 1 {
		t.Fatalf("replayed uncertain submission: HTTP %d, %d writes", got.Code, calls)
	}
}

func TestRegularBusySessionGetsNoQueueOption(t *testing.T) {
	h := NewHandler(queueSessions{stubSessions: stubSessions{send: func(string, string, func(session.Event) error) error {
		return session.ErrBusy
	}}}, "test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, messageRequest())
	if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "requestId") {
		t.Fatalf("unexpected conflict response: %d %s", rec.Code, rec.Body)
	}
}

func TestQueueSupersedesOldOfferAndDoesNotSendIfUnsupported(t *testing.T) {
	calls := 0
	h := NewHandler(queueSessions{
		stubSessions: stubSessions{send: func(string, string, func(session.Event) error) error {
			return session.ErrActiveWriter
		}},
		add: func(string, string, string) (string, error) {
			calls++
			return "", session.ErrQueueUnsupported
		},
	}, "test-token")
	first, second := writerOffer(t, h), writerOffer(t, h)
	if got := queueRequest(h, "original", "继续", first); got.Code != http.StatusConflict || calls != 0 {
		t.Fatal("superseded confirmation still valid")
	}
	if got := queueRequest(h, "original", "继续", second); got.Code != http.StatusNotImplemented || calls != 1 {
		t.Fatalf("unsupported queue got HTTP %d, %d writes", got.Code, calls)
	}
}

func TestConcurrentConfirmationsReachCodexOnce(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	h := NewHandler(queueSessions{
		stubSessions: stubSessions{send: func(string, string, func(session.Event) error) error {
			return session.ErrActiveWriter
		}},
		add: func(string, string, string) (string, error) {
			close(started)
			<-release
			return "q", nil
		},
	}, "test-token")
	issued := writerOffer(t, h)
	first := make(chan int, 1)
	go func() {
		first <- queueRequest(h, "original", "继续", issued).Code
	}()
	select {
	case <-started:
	case status := <-first:
		t.Fatalf("first confirmation failed with %d", status)
	}
	second := queueRequest(h, "original", "继续", issued)
	close(release)
	if status := <-first; status != http.StatusAccepted || second.Code != http.StatusConflict {
		t.Fatalf("got HTTP %d, %d", status, second.Code)
	}
}
