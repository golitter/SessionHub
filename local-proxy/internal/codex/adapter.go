package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const turnTimeout = 5 * time.Minute

type Adapter struct {
	Executable string
	Stderr     io.Writer
	// An explicit socket selects one existing App Server for every operation.
	SocketPath string
}

func (Adapter) Agent() string { return "codex" }

type pageResult[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"nextCursor"`
}

type thread struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Preview         string `json:"preview"`
	Cwd             string `json:"cwd"`
	ModelProvider   string `json:"modelProvider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
	UpdatedAt       int64  `json:"updatedAt"`
	Status          struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags"`
	} `json:"status"`
}

type openedThread struct {
	Thread          thread `json:"thread"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
}

// Start and resume report the active configuration at the top level.
// Keep its model and effort together, even when the effort is unset.
func (r openedThread) current() thread {
	if r.Model != "" {
		r.Thread.Model, r.Thread.ReasoningEffort = r.Model, r.ReasoningEffort
	}
	return r.Thread
}

type turn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type turnNotification struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	Turn     turn   `json:"turn"`
}

// ListSessions returns one page of unarchived local Codex sessions,
// optionally filtered by working directory.
func (a Adapter) ListSessions(ctx context.Context, cwd string, page session.PageOptions) (session.SessionPage, error) {
	if cwd != "" {
		absolute, err := filepath.Abs(cwd)
		if err != nil {
			return session.SessionPage{}, err
		}
		cwd = absolute
	}
	connection, err := a.open(ctx)
	if err != nil {
		return session.SessionPage{}, err
	}
	defer connection.close()

	params := struct {
		session.PageOptions
		Cwd            string   `json:"cwd,omitempty"`
		ModelProviders []string `json:"modelProviders"`
		SourceKinds    []string `json:"sourceKinds"`
		SortKey        string   `json:"sortKey"`
	}{page, cwd, []string{}, []string{"cli", "vscode", "exec", "appServer"}, "updated_at"}
	var result pageResult[thread]
	if err := connection.call(ctx, "thread/list", params, &result, nil); err != nil {
		return session.SessionPage{}, err
	}
	sessions := make([]session.Session, 0, len(result.Data))
	for _, item := range result.Data {
		title := item.Name
		if title == "" {
			title = item.Preview
		}
		sessions = append(sessions, session.Session{
			ID: item.ID, Agent: "codex", Title: title, Cwd: item.Cwd,
			ModelProvider: item.ModelProvider, UpdatedAt: item.UpdatedAt,
			Model: item.Model, ReasoningEffort: item.ReasoningEffort, RunStatus: item.runStatus(),
		})
	}
	return session.SessionPage{Sessions: sessions, NextCursor: result.NextCursor}, nil
}

// ReadSessionHistory returns one page of the specified session's original
// Codex turns, newest first.
func (a Adapter) ReadSessionHistory(ctx context.Context, sessionID string, page session.PageOptions) (session.HistoryPage, error) {
	if strings.TrimSpace(sessionID) == "" {
		return session.HistoryPage{}, errors.New("the session ID is required")
	}
	connection, err := a.open(ctx)
	if err != nil {
		return session.HistoryPage{}, err
	}
	defer connection.close()

	// Leave room below the gateway's 64 MiB JSON limit for escaping and
	// metadata. A single native turn cannot be split across cursors.
	return connection.readHistory(ctx, sessionID, page, 24<<20)
}

func (connection *client) readHistory(ctx context.Context, sessionID string, page session.PageOptions, budget int) (session.HistoryPage, error) {
	params := struct {
		session.PageOptions
		ThreadID      string `json:"threadId"`
		ItemsView     string `json:"itemsView"`
		SortDirection string `json:"sortDirection"`
	}{page, sessionID, "full", "desc"}
	for {
		var result pageResult[json.RawMessage]
		if err := connection.call(ctx, "thread/turns/list", params, &result, nil); err != nil {
			return session.HistoryPage{}, err
		}
		if result.Data == nil {
			result.Data = []json.RawMessage{}
		}
		size := 0
		for _, raw := range result.Data {
			size += len(raw)
		}
		// Avoid decoding tool items on oversized pages that will be
		// discarded. Count the summaries too before keeping this cursor.
		if page.IncludeActivity && (size <= budget || len(result.Data) == 1) {
			for index, raw := range result.Data {
				result.Data[index] = withActivities(raw)
				size += len(result.Data[index]) - len(raw)
			}
		}
		if size <= budget || len(result.Data) <= 1 {
			return session.HistoryPage{SessionID: sessionID, Turns: result.Data, NextCursor: result.NextCursor}, nil
		}
		// Never trim a page while keeping its original nextCursor. Ask Codex
		// for a smaller page from the same position so no turns are skipped.
		if params.Limit > 0 && len(result.Data) > params.Limit {
			return session.HistoryPage{}, errors.New("Codex exceeded the requested history limit")
		}
		params.Limit = len(result.Data) / 2
	}
}

func (a Adapter) StartSession(ctx context.Context, cwd, text string, emit func(session.Event) error) error {
	if !filepath.IsAbs(cwd) || strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: project directory and first message are required", session.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, turnTimeout)
	defer cancel()
	connection, err := a.open(ctx)
	if err != nil {
		return err
	}
	defer connection.close()

	params := map[string]string{"cwd": cwd}
	if session.ApprovalsEnabled(ctx) {
		params["sandbox"] = "workspace-write"
		params["approvalPolicy"] = "on-request"
		params["approvalsReviewer"] = "user"
	}
	var created struct {
		openedThread
		Sandbox           struct{ Type string }
		ApprovalsReviewer string
	}
	if err := connection.call(ctx, "thread/start", params, &created, nil); err != nil {
		return err
	}
	// Do not submit any input if the server substituted a broader policy
	// or routed review elsewhere. Stricter read-only workspaces are fine.
	if session.ApprovalsEnabled(ctx) && (created.ApprovalsReviewer != "user" ||
		(created.Sandbox.Type != "workspaceWrite" && created.Sandbox.Type != "readOnly")) {
		return errors.New("Codex did not confirm a restricted sandbox and manual approvals")
	}
	if strings.TrimSpace(created.Thread.ID) == "" {
		return errors.New("Codex did not return a new session ID")
	}
	if err := session.CheckProject(cwd, created.Thread.Cwd); err != nil {
		return err
	}
	target := created.current()
	if err := emit(session.Event{
		Type: "session.created", SessionID: target.ID, Cwd: cwd,
		Model: target.Model, ReasoningEffort: target.ReasoningEffort,
	}); err != nil {
		return err
	}
	// A blank thread may not have a persisted rollout until its first turn.
	return connection.startTurn(ctx, target, text, emit)
}

// SendSessionMessage resumes an existing Codex session and starts a turn with text and any images.
// It emits events until the turn finishes, the request is canceled, or an error occurs.
func (a Adapter) SendSessionMessage(ctx context.Context, sessionID, text string, emit func(session.Event) error) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(text) == "" {
		return errors.New("the session ID and message text are required")
	}
	ctx, cancel := context.WithTimeout(ctx, turnTimeout)
	defer cancel()
	connection, err := a.open(ctx)
	if err != nil {
		return err
	}
	defer connection.close()

	if connection.socket != nil {
		// Resuming a shared thread subscribes to its live turn. Avoid
		// subscribing at all if it already has an active writer.
		if err := connection.checkBeforeResume(ctx, sessionID); err != nil {
			return err
		}
	}
	var resumed openedThread
	if err := connection.call(ctx, "thread/resume", map[string]any{
		"threadId": sessionID, "excludeTurns": true,
	}, &resumed, nil); err != nil {
		// Other resume failures, including provider mismatch, also use -32600.
		var rpc *rpcError
		if errors.As(err, &rpc) && rpc.Code == -32600 && rpc.Message == "thread "+sessionID+" already has an active writer" {
			return fmt.Errorf("%w: %w", session.ErrActiveWriter, err)
		}
		return err
	}
	if resumed.Thread.ID != sessionID {
		return errors.New("Codex returned a different session ID")
	}

	return connection.startTurn(ctx, resumed.current(), text, emit)
}

func (connection *client) startTurn(ctx context.Context, target thread, text string, emit func(session.Event) error) error {
	if connection.socket != nil {
		// A shared turn/start may steer work started by another client.
		// Recheck the fresh start/resume state immediately before writing.
		if err := connection.requireIdle(ctx, target); err != nil {
			return err
		}
	}
	sessionID := target.ID
	var early []message
	var started struct {
		Turn turn `json:"turn"`
	}
	input := []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}
	// Send validated data URLs directly. In particular, never let a browser
	// choose a localImage path on the Codex host.
	for _, image := range session.Images(ctx) {
		input = append(input, map[string]any{"type": "image", "url": image.DataURL})
	}
	stop := newInterrupt(connection.socket != nil)
	params := map[string]any{"threadId": sessionID, "input": input}
	if stop.clientID != "" {
		params["clientUserMessageId"] = stop.clientID
	}
	if err := connection.call(ctx, "turn/start", params, &started, func(msg message) { early = append(early, msg) }); err != nil {
		return err
	}
	if started.Turn.ID == "" {
		return errors.New("Codex did not return a turn ID")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	accepted := session.Event{
		Type: "turn.accepted", SessionID: sessionID, TurnID: started.Turn.ID, Cwd: target.Cwd,
		Model: target.Model, ReasoningEffort: target.ReasoningEffort,
	}
	defer close(stop.reply)
	turnCtx, end := context.WithCancel(ctx)
	defer end()
	promptCtx, disablePrompts := context.WithCancel(turnCtx)
	defer disablePrompts()
	if started.Turn.Status == "inProgress" && (connection.socket == nil || stop.clientID != "") {
		accepted.Stop = func(stopCtx context.Context) error {
			disablePrompts()
			return stop.stop(stopCtx, turnCtx, connection, sessionID, started.Turn.ID)
		}
	}
	if err := emit(accepted); err != nil {
		return err
	}
	if session.ApprovalsEnabled(ctx) && accepted.Stop != nil {
		stream := approvalStream{client: connection, stop: stop, threadID: sessionID, turnID: started.Turn.ID, cwd: target.Cwd, queued: early}
		return stream.run(turnCtx, promptCtx, emit)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var msg message
		if len(early) > 0 {
			msg, early = early[0], early[1:]
		} else {
			var err error
			msg, err = connection.next(ctx)
			if err != nil {
				return fmt.Errorf("wait for Codex turn: %w", err)
			}
		}
		if stop.receive(msg) {
			continue
		}
		if done, err := connection.emitTurnEvent(ctx, msg, sessionID, started.Turn.ID, stop, emit); done || err != nil {
			return err
		}
	}
}

// QueueSessionMessage leaves the existing writer in charge of the turn.
// A queue receipt is not a turn ID. Never retry an uncertain submission.
func (a Adapter) QueueSessionMessage(ctx context.Context, sessionID, text, requestID string) (string, error) {
	if len(session.Images(ctx)) > 0 {
		return "", fmt.Errorf("%w: images require a direct turn", session.ErrQueueUnsupported)
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%w: session ID and message text are required", session.ErrInvalid)
	}
	if err := session.ValidateRequestID(requestID); err != nil {
		return "", err
	}
	connection, err := a.openWithCapabilities(ctx, map[string]bool{"experimentalApi": true})
	if err != nil {
		return "", err
	}
	defer connection.close()
	var result struct {
		Submission struct {
			ID       string `json:"id"`
			ClientID string `json:"clientUserMessageId"`
			Input    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"input"`
		} `json:"queuedSubmission"`
	}
	if err := connection.call(ctx, "thread/queue/add", map[string]any{
		"threadId": sessionID, "clientUserMessageId": requestID,
		"input": []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}},
	}, &result, nil); err != nil {
		var rpc *rpcError
		if errors.As(err, &rpc) && rpc.Code == -32601 {
			return "", fmt.Errorf("%w: %w", session.ErrQueueUnsupported, err)
		}
		return "", err
	}
	// The native receipt echoes the queued input. An inconsistent echo leaves
	// delivery uncertain, so the browser must keep the draft and check history.
	receipt := result.Submission
	if receipt.ID == "" || receipt.ClientID != requestID || len(receipt.Input) != 1 ||
		receipt.Input[0].Type != "text" || receipt.Input[0].Text != text {
		return "", errors.New("Codex returned an invalid queue receipt")
	}
	return receipt.ID, nil
}

func (c *client) emitTurnEvent(ctx context.Context, msg message, sessionID, turnID string, stop *interrupt, emit func(session.Event) error) (bool, error) {
	if msg.Method == "" || len(msg.Params) == 0 {
		return false, nil
	}
	var event turnNotification
	if err := json.Unmarshal(msg.Params, &event); err != nil {
		return false, err
	}
	if event.ThreadID != sessionID || (c.socket != nil && event.Turn.ID != "" && event.Turn.ID != turnID) {
		return false, nil
	}
	if len(msg.ID) > 0 {
		// Never answer prompts for another client, an unrelated turn, or
		// a connection-wide request with no unambiguous owner.
		if event.TurnID != turnID {
			return false, nil
		}
		return false, c.decline(ctx, msg)
	}
	eventTurnID := event.TurnID
	if eventTurnID == "" {
		eventTurnID = event.Turn.ID
	}
	completed := msg.Method == "turn/completed"
	if eventTurnID != turnID && (eventTurnID != "" || completed || c.socket != nil) {
		return false, nil
	}
	if completed && event.Turn.Status == "interrupted" {
		// The native interrupted event can precede the RPC reply.
		stop.receive(message{ID: json.RawMessage(interruptID), Result: json.RawMessage("{}")})
	}
	if (msg.Method == "item/started" || msg.Method == "item/completed") && session.ActivityEnabled(ctx) &&
		event.TurnID == turnID && (event.Turn.ID == "" || event.Turn.ID == turnID) {
		if activity, ok := activityEvent(msg, sessionID, turnID); ok {
			if err := emit(activity); err != nil {
				return false, err
			}
		}
	}
	if err := emit(session.Event{Type: "codex.event", Method: msg.Method, Params: msg.Params, Terminal: completed}); err != nil {
		return false, err
	}
	if !completed {
		return false, nil
	}
	if event.Turn.Status == "completed" {
		return true, nil
	}
	if event.Turn.Error != nil && event.Turn.Error.Message != "" {
		return true, errors.New(event.Turn.Error.Message)
	}
	return true, fmt.Errorf("Codex turn ended with status %q", event.Turn.Status)
}
