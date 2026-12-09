package session

import (
	"context"
	"encoding/json"
)

const DefaultPageSize = 25

type Adapter interface {
	ListSessions(ctx context.Context, cwd string, page PageOptions) (SessionPage, error)
	ReadSessionHistory(ctx context.Context, sessionID string, page PageOptions) (HistoryPage, error)

	// SendSessionMessage starts a turn in an existing session and calls emit
	// synchronously and stops emitting if emit returns an error. The adapter
	// marks the event carrying the final outcome as Terminal and may also
	// return an error for a failed turn.
	SendSessionMessage(ctx context.Context, sessionID, text string, emit func(Event) error) error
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
	Cwd       string          `json:"cwd,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Message   string          `json:"message,omitempty"`

	// Terminal signals that this event carries the turn's final outcome.
	Terminal bool `json:"-"`
}
