package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type queueSender interface {
	QueueSessionMessage(ctx context.Context, sessionID, text, requestID string) (string, error)
}

// Codex accepts repeated clientUserMessageIds. Keep one short-lived offer
// per thread, bound to the rejected text without retaining the draft itself.
type queueOffer struct {
	id      string
	digest  [sha256.Size]byte
	expires time.Time
}

func (o queueOffer) matches(input *messageInput) bool {
	return input.requestID != nil && o.id == *input.requestID &&
		time.Now().Before(o.expires) && o.digest == sha256.Sum256([]byte(input.text))
}

func (a *api) offerQueue(w http.ResponseWriter, input *messageInput, conflict error) {
	if _, ok := a.adapter.(queueSender); !ok {
		writeResult(w, nil, conflict)
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		writeResult(w, nil, conflict)
		return
	}
	now := time.Now()
	offer := queueOffer{
		id:      hex.EncodeToString(nonce[:]),
		digest:  sha256.Sum256([]byte(input.text)),
		expires: now.Add(5 * time.Minute),
	}
	a.mu.Lock()
	for id, previous := range a.offers {
		if !now.Before(previous.expires) {
			delete(a.offers, id)
		}
	}
	a.offers[input.sessionID] = offer
	a.mu.Unlock()
	writeJSON(w, http.StatusConflict, map[string]string{
		"code": "active_writer", "error": conflict.Error(), "requestId": offer.id,
	})
}

func (a *api) enqueue(w http.ResponseWriter, r *http.Request) {
	input := a.readMessage(w, r, "queue")
	if input == nil {
		return
	}
	sender, ok := a.adapter.(queueSender)
	if !ok {
		writeError(w, http.StatusNotImplemented, session.ErrQueueUnsupported.Error())
		return
	}
	if !a.reserve(input, true) {
		writeError(w, http.StatusConflict, "queue confirmation is invalid, expired or already used")
		return
	}
	defer a.release(input.sessionID)
	requestID := *input.requestID
	queueID, err := sender.QueueSessionMessage(r.Context(), input.sessionID, input.text, requestID)
	if errors.Is(err, session.ErrQueueUnsupported) {
		writeError(w, http.StatusNotImplemented, err.Error())
		return
	}
	if err != nil {
		writeResult(w, nil, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{
		"sessionId": input.sessionID, "requestId": requestID, "queueId": queueID,
	})
}
