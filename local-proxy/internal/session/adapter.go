package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// TurnTimeout bounds native work independently of individual RPC deadlines.
const TurnTimeout = 2 * time.Hour

const DefaultPageSize = 25

var (
	ErrInvalid = errors.New("invalid request")
	ErrBusy    = errors.New("session is busy")
	// ErrActiveWriter is a pre-submission conflict, not a failed turn.
	ErrActiveWriter        = fmt.Errorf("%w: another client holds the writer", ErrBusy)
	ErrQueueUnsupported    = errors.New("this agent does not support queuing")
	ErrNotFound            = errors.New("session not found")
	ErrSubagentUnavailable = errors.New("the agent could not verify this child session")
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

// Creator opens a fresh native session and sends its first message on the
// same connection. Emit session.created before submitting any user input.
type Creator interface {
	StartSession(ctx context.Context, cwd, text string, emit func(Event) error) error
}

// CheckProject confirms the native agent opened the selected directory,
// including when it normalizes drive letters or filesystem aliases.
func CheckProject(requested, actual string) error {
	if !filepath.IsAbs(requested) || !filepath.IsAbs(actual) {
		return errors.New("the agent did not confirm an absolute project directory")
	}
	want, err := os.Stat(requested)
	got, otherErr := os.Stat(actual)
	if err != nil || otherErr != nil || !want.IsDir() || !os.SameFile(want, got) {
		return errors.New("the agent did not open the selected project directory")
	}
	return nil
}

// AgentEnvironment strips proxy credentials and notification settings from
// a copy of the command environment before starting a local assistant.
func AgentEnvironment(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, "SESSIONHUB_TOKEN") || strings.EqualFold(key, "SESSIONHUB_PROXY_TOKEN") ||
			strings.EqualFold(key, "SESSIONHUB_MAIL_CONFIG")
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
	IncludeActivity bool   `json:"-"`
	OmitImages      bool   `json:"-"`
	Limit           int    `json:"limit,omitempty"`
	Cursor          string `json:"cursor,omitempty"`
	IncludeModel    bool   `json:"-"`
}

type Session struct {
	RunStatus         string `json:"runStatus,omitempty"`
	ID                string `json:"id"`
	Agent             string `json:"agent"`
	Title             string `json:"title"`
	Cwd               string `json:"cwd"`
	Independent       bool   `json:"independent,omitempty"`
	HistoryProjectID  string `json:"historyProjectId,omitempty"`
	ReadOnly          bool   `json:"readOnly,omitempty"`
	RequiresMigration bool   `json:"requiresMigration,omitempty"`
	Blank             bool   `json:"blank,omitempty"`
	OriginalCwd       string `json:"originalCwd,omitempty"`
	ModelProvider     string `json:"modelProvider"`
	Model             string `json:"model,omitempty"`
	ReasoningEffort   string `json:"reasoningEffort,omitempty"`
	ModelSeq          *int64 `json:"modelSeq,omitempty"`
	UpdatedAt         int64  `json:"updatedAt"`
}

type SessionPage struct {
	Sessions   []Session `json:"sessions"`
	NextCursor *string   `json:"nextCursor"`
}

type HistoryPage struct {
	RunningForMS    *int64            `json:"runningForMs,omitempty"`
	SessionID       string            `json:"sessionId"`
	Turns           []json.RawMessage `json:"turns"`
	NextCursor      *string           `json:"nextCursor"`
	ModelProvider   string            `json:"modelProvider,omitempty"`
	Model           string            `json:"model,omitempty"`
	ReasoningEffort string            `json:"reasoningEffort,omitempty"`
	ModelSeq        *int64            `json:"modelSeq,omitempty"`
}

type Event struct {
	Activity      *Activity `json:"activity,omitempty"`
	Approval      *Approval `json:"approval,omitempty"`
	ApprovalToken string    `json:"approvalToken,omitempty"`
	// Stop is bound to the native turn on this operation's own connection.
	// Only the originating HTTP stream gets a short-lived, opaque token.
	Stop            func(context.Context) error `json:"-"`
	StopToken       string                      `json:"stopToken,omitempty"`
	Type            string                      `json:"type"`
	SessionID       string                      `json:"sessionId,omitempty"`
	TurnID          string                      `json:"turnId,omitempty"`
	RequestID       string                      `json:"requestId,omitempty"`
	Cwd             string                      `json:"cwd,omitempty"`
	Independent     bool                        `json:"independent,omitempty"`
	Model           string                      `json:"model,omitempty"`
	ReasoningEffort string                      `json:"reasoningEffort,omitempty"`
	Method          string                      `json:"method,omitempty"`
	Params          json.RawMessage             `json:"params,omitempty"`
	Message         string                      `json:"message,omitempty"`
	ErrorCode       string                      `json:"errorCode,omitempty"`

	// Terminal signals that this event carries the turn's final outcome.
	Terminal bool `json:"-"`
}
