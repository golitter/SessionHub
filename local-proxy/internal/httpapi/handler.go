package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const responseWriteTimeout = 15 * time.Second

type api struct {
	adapter session.Adapter
	mu      sync.Mutex
	active  map[string]bool
}

func NewHandler(adapter session.Adapter, token string) http.Handler {
	api := &api{adapter: adapter, active: make(map[string]bool)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/sessions", api.list)
	mux.HandleFunc("GET /api/v1/sessions/{id}/history", api.history)
	mux.HandleFunc("POST /api/v1/sessions/{id}/messages", api.send)
	authorization := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), authorization) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "a SessionHub bearer token is required")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page, err := pageOptions(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.adapter.ListSessions(r.Context(), query.Get("cwd"), page)
	writeResult(w, result, err)
}

func (a *api) history(w http.ResponseWriter, r *http.Request) {
	page, err := pageOptions(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sessionID := r.PathValue("id")
	if strings.TrimSpace(sessionID) == "" {
		writeError(w, http.StatusBadRequest, "the session ID is required")
		return
	}
	result, err := a.adapter.ReadSessionHistory(r.Context(), sessionID, page)
	writeResult(w, result, err)
}

func (a *api) send(w http.ResponseWriter, r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "use Content-Type: application/json")
		return
	}
	sessionID := r.PathValue("id")
	if strings.TrimSpace(sessionID) == "" {
		writeError(w, http.StatusBadRequest, "the session ID is required")
		return
	}
	var body struct {
		Text      string          `json:"text"`
		RequestID json.RawMessage `json:"requestId"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "provide a JSON object with message text")
		return
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF || strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "provide one JSON object with non-empty message text")
		return
	}
	var requestID *string
	if body.RequestID != nil {
		if err := json.Unmarshal(body.RequestID, &requestID); err != nil || requestID == nil {
			writeError(w, http.StatusBadRequest, "requestId must be a string")
			return
		}
	}
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	var streaming, terminal bool
	var acceptedID string
	var writeErr error
	emit := func(event session.Event) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		deadlineErr := controller.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
		if deadlineErr != nil && !errors.Is(deadlineErr, http.ErrNotSupported) {
			writeErr = deadlineErr
			return writeErr
		}
		if !streaming {
			w.Header().Set("Content-Type", "application/x-ndjson")
			streaming = true
			acceptedID = event.RequestID
		}
		if writeErr = encoder.Encode(event); writeErr != nil {
			return writeErr
		}
		if writeErr = controller.Flush(); writeErr != nil {
			return writeErr
		}
		terminal = terminal || event.Terminal
		// Clear the deadline during assistant work, and retain it for the final HTTP flush.
		if deadlineErr == nil && !terminal {
			writeErr = controller.SetWriteDeadline(time.Time{})
		}
		return writeErr
	}
	var err error
	if a.reserve(sessionID) {
		defer a.release(sessionID)
		err = session.Send(r.Context(), a.adapter, sessionID, body.Text, requestID, emit)
	} else if reader, ok := a.adapter.(session.CompletedReplayer); ok && requestID != nil {
		err = reader.ReplaySessionMessage(r.Context(), sessionID, body.Text, *requestID, emit)
	} else {
		writeError(w, http.StatusConflict, "SessionHub is already sending a message to this session")
		return
	}
	if err == nil || terminal || writeErr != nil || r.Context().Err() != nil {
		return
	}
	if streaming {
		_ = emit(session.Event{Type: "turn.error", SessionID: sessionID, RequestID: acceptedID, Message: err.Error(), Terminal: true})
	} else {
		writeResult(w, nil, err)
	}
}

func (a *api) reserve(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active[sessionID] {
		return false
	}
	a.active[sessionID] = true
	return true
}

func (a *api) release(sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.active, sessionID)
}

func pageOptions(query url.Values) (session.PageOptions, error) {
	limit := session.DefaultPageSize
	if value := query.Get("limit"); value != "" {
		number, err := strconv.ParseUint(value, 10, 31)
		if err != nil || number == 0 {
			return session.PageOptions{}, errors.New("limit must be a positive integer")
		}
		limit = int(number)
	}
	return session.PageOptions{Limit: limit, Cursor: query.Get("cursor")}, nil
}

func writeResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, session.ErrInvalid):
			status = http.StatusBadRequest
		case errors.Is(err, session.ErrBusy):
			status = http.StatusConflict
		case errors.Is(err, session.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(responseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
