package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const DefaultPageSize = 25

var (
	ErrInvalid = errors.New("invalid request")
	ErrBusy    = errors.New("session is busy")
	// ErrActiveWriter is a pre-submission conflict, not a failed turn.
	ErrActiveWriter     = fmt.Errorf("%w: another client holds the writer", ErrBusy)
	ErrQueueUnsupported = errors.New("this agent does not support queuing")
	ErrNotFound         = errors.New("session not found")
)

type Adapter interface {
	ListSessions(ctx context.Context, cwd string, page PageOptions) (SessionPage, error)
	ReadSessionHistory(ctx context.Context, sessionID string, page PageOptions) (HistoryPage, error)

	// SendSessionMessage starts a turn in an existing session and calls emit
	// synchronously and stops emitting if emit returns an error. The adapter
	// marks the event carrying the final outcome as Terminal and may also
	// return an error for a failed turn.
	SendSessionMessage(ctx context.Context, sessionID, text string, emit func(Event) error) error
}

// AgentEnvironment strips proxy credentials and notification settings from
// a copy of the command environment before starting a local assistant.
func AgentEnvironment(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, "SESSIONHUB_TOKEN") || strings.EqualFold(key, "SESSIONHUB_MAIL_CONFIG")
	})
}

// RetryableSender supports replay of one native request without queuing a
// second prompt. Never silently discard a caller's request ID.
type RetryableSender interface {
	SendSessionMessageWithID(ctx context.Context, sessionID, text, requestID string, emit func(Event) error) error
}

// CompletedReplayer may read a finished request while a writer holds the
// session. It must never submit input and returns ErrBusy if no result exists.
type CompletedReplayer interface {
	ReplaySessionMessage(ctx context.Context, sessionID, text, requestID string, emit func(Event) error) error
}

func ValidateRequestID(id string) error {
	if id == "" || len(id) > 128 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "\r\n") {
		return fmt.Errorf("%w: provide a non-empty requestId of up to 128 bytes without surrounding spaces or newlines", ErrInvalid)
	}
	return nil
}

func Send(ctx context.Context, adapter Adapter, id, text string, requestID *string, emit func(Event) error) error {
	if requestID == nil {
		return adapter.SendSessionMessage(ctx, id, text, emit)
	}
	if err := ValidateRequestID(*requestID); err != nil {
		return err
	}
	sender, ok := adapter.(RetryableSender)
	if !ok {
		return fmt.Errorf("%w: this agent does not support requestId", ErrInvalid)
	}
	return sender.SendSessionMessageWithID(ctx, id, text, *requestID, emit)
}

type PageOptions struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type Session struct {
	ID            string `json:"id"`
	Agent         string `json:"agent"`
	Title         string `json:"title"`
	Cwd           string `json:"cwd"`
	OriginalCwd   string `json:"originalCwd,omitempty"`
	ModelProvider string `json:"modelProvider"`
	UpdatedAt     int64  `json:"updatedAt"`
}

type SessionPage struct {
	Sessions   []Session `json:"sessions"`
	NextCursor *string   `json:"nextCursor"`
}

type HistoryPage struct {
	SessionID  string            `json:"sessionId"`
	Turns      []json.RawMessage `json:"turns"`
	NextCursor *string           `json:"nextCursor"`
}

type Event struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId,omitempty"`
	TurnID    string          `json:"turnId,omitempty"`
	RequestID string          `json:"requestId,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Message   string          `json:"message,omitempty"`
	ErrorCode string          `json:"errorCode,omitempty"`

	// Terminal signals that this event carries the turn's final outcome.
	Terminal bool `json:"-"`
}
