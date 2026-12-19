package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type stopInput struct {
	Token     string `json:"stopToken"`
	TurnID    string `json:"turnId"`
	RequestID string `json:"requestId"`
}

type stopGrant struct {
	input stopInput
	stop  func(context.Context) error
	done  chan struct{}
}

// A session ID or an ID found in history is not proof of ownership. Only
// the response to the original submission carries this per-turn secret.
func (a *api) grantStop(event *session.Event) *stopGrant {
	if event.Stop == nil || (event.TurnID == "") == (event.RequestID == "") {
		return nil
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.active[event.SessionID] || a.stops[event.SessionID] != nil {
		return nil
	}
	event.StopToken = hex.EncodeToString(secret[:])
	grant := &stopGrant{input: stopInput{event.StopToken, event.TurnID, event.RequestID}, stop: event.Stop}
	a.stops[event.SessionID] = grant
	return grant
}

func (a *api) retireStop(id string, g *stopGrant) {
	if g == nil {
		return
	}
	a.mu.Lock()
	delete(a.stops, id)
	done := g.done
	a.mu.Unlock()
	// A delayed DSH cancellation must never race a subsequent submission.
	if done != nil {
		<-done
	}
}

func (a *api) stop(w http.ResponseWriter, r *http.Request) {
	if !jsonContent(r) {
		writeError(w, 415, "use Content-Type: application/json")
		return
	}
	var input stopInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || r.URL.ForceQuery || dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF ||
		input.Token == "" || (input.TurnID == "") == (input.RequestID == "") {
		writeError(w, 400, "provide the stop token and exactly one turn or request ID")
		return
	}
	id := r.PathValue("id")
	a.mu.Lock()
	g := a.stops[id]
	if g == nil || g.input != input || g.done != nil {
		a.mu.Unlock()
		writeError(w, 409, "无法确认当前任务属于本次发送，未请求停止。")
		return
	}
	g.done = make(chan struct{})
	// Revoke immediately, but let native cancellation withdraw the prompt.
	// An early denial can advance the DSH cursor before session/cancel.
	pending := a.approvals[id]
	delete(a.approvals, id)
	a.mu.Unlock()
	err := a.invokeStop(r.Context(), g)
	if pending != nil {
		pending.answer <- "decline"
	}
	if errors.Is(err, session.ErrBusy) {
		writeError(w, 409, "无法确认当前任务属于本次发送，未请求停止。")
		return
	}
	if err != nil {
		writeError(w, 502, "未能确认停止请求，请等待本轮结果。")
		return
	}
	writeJSON(w, 202, map[string]any{"sessionId": id, "accepted": true})
}

func (a *api) invokeStop(ctx context.Context, g *stopGrant) (err error) {
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		close(g.done)
		// Ownership checks may run before the user message is recorded.
		// Allow a fresh explicit click after a refused check.
		if errors.Is(err, session.ErrBusy) {
			g.done = nil
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return g.stop(ctx)
}
