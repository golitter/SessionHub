package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

func (a *Adapter) StartSession(ctx context.Context, cwd, text string, emit func(session.Event) error) error {
	if !filepath.IsAbs(cwd) || strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: project directory and first message are required", session.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, session.TurnTimeout)
	defer cancel()
	requestID, err := newID()
	if err != nil {
		return err
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	if err := a.call(ctx, "session/create", map[string]string{"cwd": cwd}, &created); err != nil {
		return err
	}
	id := created.SessionID
	if strings.TrimSpace(id) == "" {
		return errors.New("DSH did not return a new session ID")
	}
	actual, err := a.workingDirectory(ctx, id)
	if err != nil {
		return err
	}
	if err := session.CheckProject(cwd, actual); err != nil {
		return err
	}
	if err := emit(session.Event{Type: "session.created", SessionID: id, Cwd: cwd, RequestID: requestID}); err != nil {
		return err
	}
	return a.runTurn(ctx, id, cwd, text, requestID, turn{}, emit)
}

func (a *Adapter) SendSessionMessage(ctx context.Context, id, text string, emit func(session.Event) error) error {
	return a.send(ctx, id, text, nil, false, emit)
}

func (a *Adapter) SendSessionMessageWithID(ctx context.Context, id, text, requestID string, emit func(session.Event) error) error {
	return a.send(ctx, id, text, &requestID, false, emit)
}

func (a *Adapter) ReplaySessionMessage(ctx context.Context, id, text, requestID string, emit func(session.Event) error) error {
	return a.send(ctx, id, text, &requestID, true, emit)
}

func (a *Adapter) send(ctx context.Context, id, text string, suppliedID *string, readOnly bool, emit func(session.Event) error) error {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: session ID and text are required", session.ErrInvalid)
	}
	if suppliedID != nil {
		if err := session.ValidateRequestID(*suppliedID); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, session.TurnTimeout)
	defer cancel()

	cwd, err := a.workingDirectory(ctx, id)
	if err != nil {
		return err
	}
	var requestID string
	var result turn
	if suppliedID != nil {
		requestID = *suppliedID
		result, err = a.requestTurn(ctx, id, requestID, text, false)
	} else {
		requestID, err = newID()
	}
	if err != nil {
		return err
	}

	if readOnly && !result.finished() {
		return session.ErrBusy
	}
	return a.runTurn(ctx, id, cwd, text, requestID, result, emit)
}

func (a *Adapter) runTurn(ctx context.Context, id, cwd, text, requestID string, result turn, emit func(session.Event) error) error {
	// A finished request needs neither a writer nor an idle session.
	replay := result.finished()
	if !replay {
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			return fmt.Errorf("DSH working directory is unavailable: %q", cwd)
		}
		if err := a.submit(ctx, id, requestID, text); err != nil {
			return err
		}
	}
	accepted := session.Event{Type: "turn.accepted", SessionID: id, Cwd: cwd, RequestID: requestID}
	if result.ID == "" {
		// Cancellation of the HTTP stream does not cancel native execution.
		// A later approval would otherwise wait for a browser that is gone.
		defer func() {
			if ctx.Err() != nil && a.lifetime != nil {
				go a.declineDetached(id, requestID, text, session.Images(ctx))
			}
		}()
		turnCtx, end := context.WithCancel(ctx)
		defer end()
		accepted.Stop = func(stopCtx context.Context) error {
			if turnCtx.Err() != nil {
				return session.ErrBusy
			}
			return a.stopTurn(stopCtx, turnCtx, id, requestID, text)
		}
	}
	if err := emit(accepted); err != nil {
		return err
	}
	if !replay {
		var err error
		result, err = a.waitForTurn(ctx, id, requestID, text, result.ID == "", emit)
		if err != nil {
			return err
		}
	}
	return result.emitResult(id, requestID, emit)
}

func (a *Adapter) submit(ctx context.Context, id, requestID, text string) error {
	// The native Host resolves the existing session's workspace and preset.
	// It persists requestId even when the caller loses the first response.
	var receipt struct {
		Accepted bool `json:"accepted"`
	}
	if err := a.call(ctx, "session/prompt", map[string]any{
		"sessionId": id, "requestId": requestID, "mode": "queue",
		"content": promptContent(ctx, text),
	}, &receipt); err != nil {
		return err
	}
	if !receipt.Accepted {
		return errors.New("DSH did not accept the prompt")
	}
	return nil
}

func (t turn) finished() bool {
	return t.ID != "" && t.Status != "inProgress"
}

func (t turn) emitResult(id, requestID string, emit func(session.Event) error) error {
	// Preserve the recorded turn/end ID even for an empty result, so the
	// client can distinguish a finished request from a transport failure.
	fail := func(failure error) error {
		if err := emit(session.Event{
			Type: "turn.error", SessionID: id, TurnID: t.ID, RequestID: requestID,
			Message: failure.Error(), ErrorCode: t.ErrorCode, Terminal: true,
		}); err != nil {
			return err
		}
		return failure
	}
	if t.Status == "aborted" {
		t.ErrorCode = "aborted"
		return fail(errors.New("已停止生成"))
	}
	if t.ErrorCode != "" {
		return fail(fmt.Errorf("DSH turn failed (%s): %s", t.ErrorCode, failureHint(t.ErrorCode)))
	}
	if t.Status != "completed" {
		return fail(fmt.Errorf("DSH turn ended with status %q", t.Status))
	}
	replied := false
	for _, it := range t.Items {
		if it.Type != "agentMessage" {
			continue
		}
		replied = true
		data, err := json.Marshal(map[string]any{"threadId": id, "turnId": t.ID, "item": it})
		if err != nil {
			return err
		}
		if err := emit(session.Event{Type: "dsh.event", Method: "item/completed", SessionID: id, TurnID: t.ID, RequestID: requestID, Params: data}); err != nil {
			return err
		}
	}
	if !replied {
		return fail(errors.New("DSH turn has no assistant reply"))
	}
	data, err := json.Marshal(map[string]any{"threadId": id, "turn": map[string]string{"id": t.ID, "status": t.Status}})
	if err != nil {
		return err
	}
	return emit(session.Event{Type: "dsh.event", Method: "turn/completed", SessionID: id, TurnID: t.ID, RequestID: requestID, Params: data, Terminal: true})
}

// Do not forward raw provider diagnostics from the session log.
func failureHint(code string) string {
	switch code {
	case "AUTH", "INVALID_CREDENTIAL", "MISSING_CREDENTIAL", "ACCOUNT_SIGN_IN_REQUIRED", "ACCOUNT_TOKEN_INVALID":
		return "check the model credentials in DSH"
	case "INVALID_REQUEST":
		return "check the request input and model settings"
	default:
		return "check the failed turn in DSH"
	}
}

func (a *Adapter) workingDirectory(ctx context.Context, id string) (string, error) {
	items, _, err := a.summaries(ctx)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		if item.ID != id {
			continue
		}
		if item.Origin == "subagent" {
			return "", fmt.Errorf("%w: DSH subagent sessions are read-only", session.ErrInvalid)
		}
		if item.FormatStatus == "migration-required" {
			return "", fmt.Errorf("%w: open the session in DSH to finish migration before sending", session.ErrInvalid)
		}
		// Inactive sessions may only have a partial or stale listing hint.
		if item.Projections.Kind != "sequenced" {
			var current projections
			if err := a.call(ctx, "session/projections", map[string]string{"sessionId": id}, &current); err != nil {
				return "", err
			}
			if current.Kind != "sequenced" {
				return "", errors.New("cannot confirm the working directory. Reopen the session in DSH")
			}
			item.Projections = current
		}
		// Existing sessions pin their own preset. An unrestricted or auto
		// preset can bypass the approval channel completely. Do not switch
		// presets on the user's behalf, even for a single submission.
		preset := item.Projections.Values.Permissions.CurrentValue
		if preset != "read-only" && preset != "workspace-write" && (preset != "" || session.ApprovalsEnabled(ctx)) {
			return "", fmt.Errorf("%w: 无法确认 DSH 会话启用了逐次审批，请在 DSH 中选择 workspace-write 或 read-only", session.ErrInvalid)
		}
		return item.directory(), nil
	}
	return "", session.ErrNotFound
}

func (a *Adapter) waitForTurn(ctx context.Context, id, requestID, text string, submitted bool, emit func(session.Event) error) (turn, error) {
	watch := submitted && emit != nil && session.ActivityEnabled(ctx)
	var progress activityProgress
	request := map[string]any{"sessionId": id, "timeoutMs": 10000, "maxMessages": 1}
	if watch {
		request["timeoutMs"] = 1000
	}
	for {
		if watch && progress.cursor > 0 {
			request["timeoutMs"] = 1000
			request["afterSeq"] = progress.cursor
		}
		var result struct {
			Reason string `json:"reason"`
			State  struct {
				Cursor  int64    `json:"cursor"`
				Pending []string `json:"pendingInput"`
			} `json:"state"`
		}
		if err := a.call(ctx, "session/wait", request, &result); err != nil {
			return turn{}, err
		}
		if watch && result.Reason == "timeout" && progress.advance(ctx, a, id, result.State.Cursor) {
			if err := progress.publish(id, requestID, progress.tools.activities("inProgress"), emit); err != nil {
				return turn{}, err
			}
			continue
		}
		// Wait reports the state of the whole session. Another request can
		// already be running or waiting for input when this one finishes.
		t, err := a.requestTurn(ctx, id, requestID, text, watch)
		if watch && err == nil {
			progress.cursor, progress.tools = t.last, t.tools
			if t.last == 0 {
				// The request is still queued or attribution is ambiguous.
				// Keep the normal cadence instead of rescanning history.
				request["timeoutMs"] = 10000
				delete(request, "afterSeq")
			}
			if err := progress.publish(id, requestID, t.tools.activities(t.Status), emit); err != nil {
				return turn{}, err
			}
		}
		if err != nil || t.finished() {
			return t, err
		}
		switch result.Reason {
		case "idle":
			if t.ID == "" {
				return turn{}, errors.New("DSH did not write the requested user message")
			}
			return turn{}, errors.New("DSH is idle but the requested turn has not finished")
		case "input-required":
			// A replay does not own the original submission's approvals.
			if submitted && t.ID != "" && len(result.State.Pending) == 1 && result.State.Pending[0] == "approval" {
				if err := a.resolveApproval(ctx, id, requestID, text); err != nil {
					return turn{}, fmt.Errorf("DSH approval: %w", err)
				}
				continue
			}
			return turn{}, fmt.Errorf("DSH input-required: %s", strings.Join(result.State.Pending, ", "))
		case "timeout":
			continue
		default:
			return turn{}, fmt.Errorf("unknown DSH wait result %q", result.Reason)
		}
	}
}

// An idle Host or an old assistant message alone is not proof of delivery.
// A replay may refer to a turn older than the most recently completed one.
func (a *Adapter) requestTurn(ctx context.Context, id, requestID, text string, includeActivity bool) (turn, error) {
	var match turn
	var mismatch bool
	err := a.walkTurns(ctx, id, "", false, includeActivity, func(t turn) bool {
		for i, it := range t.Items {
			if it.Type == "userMessage" && it.RequestID == requestID {
				match = t
				match.Items = t.Items[i+1:]
				mismatch = !matchesPrompt(ctx, it.Content, text)
				if !includeActivity {
					return false
				}
				// A multi-prompt turn cannot safely attribute its tools to
				// one request. Only events after our own prompt are eligible.
				for _, other := range t.Items {
					if other.Type == "userMessage" && other.seq != it.seq {
						match.tools, match.last = nil, 0
						break
					}
				}
				for len(match.tools) > 0 && match.tools[0].seq <= it.seq {
					match.tools = match.tools[1:]
				}
				return false
			}
		}
		return true
	})
	if err != nil {
		return turn{}, err
	}
	if mismatch {
		return turn{}, fmt.Errorf("%w: DSH requestId already belongs to a different message", session.ErrInvalid)
	}
	return match, nil
}
