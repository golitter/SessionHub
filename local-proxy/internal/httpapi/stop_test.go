package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func stopRequest(h http.Handler, id, body string) int {
	r := httptest.NewRequest("POST", "/api/v1/sessions/"+id+"/stop", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestStopRequiresAnActiveWebTurn(t *testing.T) {
	h := NewHandler(stubSessions{}, "test-token")
	for body, want := range map[string]int{
		`{}`: 400, `{"stopToken":"s"}`: 400, `{"turnId":"x"}`: 400,
		`{"stopToken":"s","requestId":"r","turnId":"t"}`:     400,
		`{"stopToken":"s","turnId":"t","sessionId":"other"}`: 400,
		`{"stopToken":"s","turnId":"t"} {}`:                  400,
		`{"stopToken":"s","turnId":"t"}`:                     409,
	} {
		if got := stopRequest(h, "original", body); got != want {
			t.Errorf("%s: got %d want %d", body, got, want)
		}
	}
}

func TestOnlyOriginatingStreamCanStopItsTurn(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h := NewHandler(stubSessions{send: func(id, text string, emit func(session.Event) error) error {
		if err := emit(session.Event{Type: "turn.accepted", SessionID: id, TurnID: "t", Stop: func(context.Context) error { calls.Add(1); return nil }}); err != nil {
			return err
		}
		close(ready)
		<-release
		return emit(session.Event{Type: "turn.error", Terminal: true, SessionID: id})
	}}, "test-token")
	done := make(chan struct{})
	stream := httptest.NewRecorder()
	go func() { defer close(done); h.ServeHTTP(stream, messageRequest()) }()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not start")
	}
	var accepted struct{ StopToken string }
	if err := json.Unmarshal(stream.Body.Bytes(), &accepted); err != nil || len(accepted.StopToken) < 32 {
		close(release)
		t.Fatal("missing stop token")
	}
	body := `{"stopToken":"` + accepted.StopToken + `","turnId":"t"}`
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{"other", body, 409},
		{"original", strings.Replace(body, "t\"}", "z\"}", 1), 409},
		{"original", strings.Replace(body, accepted.StopToken, "invalid", 1), 409},
		{"original", body, 202},
		{"original", body, 409},
	} {
		if got := stopRequest(h, tc.id, tc.body); got != tc.want {
			t.Errorf("stop %s: got %d want %d", tc.id, got, tc.want)
		}
	}
	close(release)
	<-done
	if got := stopRequest(h, "original", body); got != 409 || calls.Load() != 1 {
		t.Errorf("late stop %d, native calls %d", got, calls.Load())
	}
}

func TestStopExpiresBeforeNativeCleanup(t *testing.T) {
	var h http.Handler
	stream := httptest.NewRecorder()
	h = NewHandler(stubSessions{send: func(id, text string, emit func(session.Event) error) error {
		calls := 0
		err := emit(session.Event{Type: "turn.accepted", SessionID: id, RequestID: "r", Stop: func(context.Context) error {
			calls++
			return session.ErrBusy
		}})
		if err != nil {
			return err
		}
		var accepted session.Event
		if err := json.Unmarshal(stream.Body.Bytes(), &accepted); err != nil {
			t.Fatal(err)
		}
		body := `{"stopToken":"` + accepted.StopToken + `","requestId":"r"}`
		for n := 1; n <= 2; n++ {
			if got := stopRequest(h, id, body); got != 409 || calls != n {
				t.Fatalf("pending ownership %d, calls %d", got, calls)
			}
		}
		if err := emit(session.Event{Type: "turn.error", Terminal: true, SessionID: id}); err != nil {
			return err
		}
		if got := stopRequest(h, id, body); got != 409 || calls != 2 {
			t.Errorf("late stop %d, calls %d", got, calls)
		}
		return nil
	}}, "test-token")
	h.ServeHTTP(stream, messageRequest())
}
