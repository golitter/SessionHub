package dsh

import (
	"context"
	"encoding/json"
	"errors"

	"sessionhub/local-proxy/internal/session"
)

// session/cancel affects whatever is running, even if our prompt is still
// queued. Recheck the live state at the same cursor immediately before use.
func (a *Adapter) stopTurn(ctx, turnCtx context.Context, id, requestID, text string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	unlink := context.AfterFunc(turnCtx, cancel)
	defer unlink()
	cursor, err := a.ownedTurn(ctx, turnCtx, id, requestID, text, nil)
	if err != nil {
		return err
	}
	if err := a.liveTurn(ctx, id, cursor, false); err != nil {
		return err
	}
	if turnCtx.Err() != nil {
		return session.ErrBusy
	}
	var reply struct{ Accepted bool }
	if err := a.call(ctx, "session/cancel", map[string]string{"sessionId": id}, &reply); err != nil {
		return err
	}
	if !reply.Accepted {
		return errors.New("DSH did not accept cancellation")
	}
	return nil
}

func (a *Adapter) liveTurn(ctx context.Context, id string, cursor int64, approval bool) error {
	var state struct {
		Cursor          int64
		Active, Running bool
		Queue           []json.RawMessage
		PendingInput    []string
	}
	if err := a.call(ctx, "session/state", map[string]string{"sessionId": id}, &state); err != nil {
		return err
	}
	if !state.Active || !state.Running || state.Cursor != cursor || state.Queue == nil || len(state.Queue) != 0 {
		return session.ErrBusy
	}
	if approval && (len(state.PendingInput) != 1 || state.PendingInput[0] != "approval") {
		return session.ErrBusy
	}
	return nil
}

// History views can skip an empty turn or hide an intervening user prompt.
// Walk the contiguous tail of the log instead, stopping at the first boundary.
func (a *Adapter) ownedTurn(ctx, turnCtx context.Context, id, requestID, text string, observe func(record)) (int64, error) {
	request := map[string]any{"address": map[string]string{"kind": "session", "sessionId": id}, "maxMessages": 50}
	var cursor, seq int64
	matched := false
	for {
		var page struct {
			Cursor  int64
			Records []record
			HasMore bool
		}
		if err := a.call(ctx, "session/events", request, &page); err != nil {
			return 0, err
		}
		if cursor == 0 {
			cursor, seq = page.Cursor, page.Cursor
		}
		if cursor <= 0 || cursor != page.Cursor || len(page.Records) == 0 {
			return 0, session.ErrBusy
		}
		for i := len(page.Records) - 1; i >= 0; i-- {
			e := page.Records[i].Event
			if e.Seq != seq || e.Type == "" {
				return 0, session.ErrBusy
			}
			seq--
			if observe != nil && !matched {
				observe(page.Records[i])
			}
			switch e.Type {
			case "turn/start":
				if !matched {
					return 0, session.ErrBusy
				}
				return cursor, nil
			case "turn/end", "session/end-seed":
				return 0, session.ErrBusy
			case "user/message":
				var msg message
				if json.Unmarshal(e.Data, &msg) != nil || msg.Source.Kind == "" {
					return 0, session.ErrBusy
				}
				if msg.Source.Kind == "user" {
					if matched || msg.Source.RPCID != requestID || !matchesPrompt(turnCtx, msg.userContent(), text) {
						return 0, session.ErrBusy
					}
					matched = true
				}
			}
		}
		if !page.HasMore || seq < 0 {
			return 0, session.ErrBusy
		}
		request["beforeSeq"] = seq + 1
	}
}
