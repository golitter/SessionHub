package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// One reader per turn. While the synchronous browser prompt owns the event
// emitter, keep servicing interrupts and native cancellations. Replay other
// notifications in arrival order after the prompt returns.
type approvalStream struct {
	*client
	stop                  *interrupt
	threadID, turnID, cwd string
	incoming              chan received
	queued                []message
	patches               map[string]string
}

func (s *approvalStream) run(ctx, promptCtx context.Context, emit func(session.Event) error) error {
	readCtx, cancel := context.WithCancel(ctx)
	s.incoming = make(chan received)
	go func() {
		defer close(s.incoming)
		for {
			msg, err := s.read(readCtx, true)
			select {
			case s.incoming <- received{msg, err}:
			case <-readCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		for range s.incoming {
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var msg message
		if len(s.queued) > 0 {
			msg, s.queued = s.queued[0], s.queued[1:]
		} else {
			item := <-s.incoming
			if item.err != nil {
				return fmt.Errorf("wait for Codex turn: %w", item.err)
			}
			msg = item.message
		}
		if s.stop.receive(msg) {
			continue
		}
		if msg.Method != "" && len(msg.ID) > 0 {
			if err := s.answer(ctx, promptCtx, msg); err != nil {
				return err
			}
			continue
		}
		s.trackPatch(msg)
		if done, err := s.emitTurnEvent(ctx, msg, s.threadID, s.turnID, s.stop, emit); done || err != nil {
			return err
		}
	}
}

type itemEvent struct {
	turnNotification
	ItemID    string
	RequestID json.RawMessage
	Changes   json.RawMessage
	Item      struct {
		ID, Type string
		Changes  json.RawMessage
	}
}

func (s *approvalStream) trackPatch(msg message) {
	if msg.Method != "item/started" && msg.Method != "item/completed" && msg.Method != "item/fileChange/patchUpdated" {
		return
	}
	var e itemEvent
	if json.Unmarshal(msg.Params, &e) != nil || e.ThreadID != s.threadID || e.TurnID != s.turnID {
		return
	}
	if msg.Method == "item/completed" {
		delete(s.patches, e.Item.ID)
		return
	}
	if msg.Method == "item/started" {
		if e.Item.Type != "fileChange" {
			return
		}
		e.ItemID, e.Changes = e.Item.ID, e.Item.Changes
	}
	if s.patches == nil {
		s.patches = make(map[string]string)
	}
	delete(s.patches, e.ItemID)
	if detail := patchDetail(e.Changes); detail != "" && len(s.patches) < 32 {
		s.patches[e.ItemID] = detail
	}
}

func (s *approvalStream) invalidates(m message, requestID json.RawMessage, itemID string) bool {
	switch m.Method {
	case "turn/completed", "serverRequest/resolved", "item/completed", "item/fileChange/patchUpdated":
	default:
		return false
	}
	var e itemEvent
	if json.Unmarshal(m.Params, &e) != nil || e.ThreadID != s.threadID {
		return false
	}
	switch m.Method {
	case "serverRequest/resolved":
		return string(e.RequestID) == string(requestID)
	case "turn/completed":
		return e.Turn.ID == s.turnID || e.TurnID == s.turnID
	default:
		return e.TurnID == s.turnID && (e.Item.ID == itemID || e.ItemID == itemID)
	}
}

// Await either a local browser decision or a reply to an ownership check.
// No handler calls emit concurrently with AskApproval. Never reply to an
// already resolved request, even if another client resolved it during review.
func (s *approvalStream) wait(ctx context.Context, req message, itemID, checkID string, decision <-chan string) (string, error) {
	invalidated := func(m message) (string, bool) {
		if !s.invalidates(m, req.ID, itemID) {
			return "", false
		}
		if m.Method == "item/fileChange/patchUpdated" {
			// The request is still pending, but the displayed patch is no
			// longer current. Finish checking ownership before declining.
			delete(s.patches, itemID)
			return "decline", decision != nil
		}
		return "", true
	}
	for _, m := range s.queued {
		if result, ok := invalidated(m); ok {
			return result, nil
		}
	}
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case answer := <-decision:
			return answer, nil
		case r, ok := <-s.incoming:
			if !ok {
				return "", errors.New("Codex closed while awaiting approval")
			}
			if r.err != nil {
				return "", r.err
			}
			m := r.message
			if s.stop.receive(m) {
				continue
			}
			if m.Method == "" && checkID != "" && string(m.ID) == checkID {
				if m.Error != nil || !s.stop.owns(m.Result, s.turnID) {
					return "", nil
				}
				return "owned", nil
			}
			if len(s.queued) >= 256 {
				return "", errors.New("too many pending Codex events during approval")
			}
			s.queued = append(s.queued, m)
			if result, ok := invalidated(m); ok {
				return result, nil
			}
		}
	}
}

func (s *approvalStream) owns(ctx context.Context, req message, itemID string) (bool, error) {
	if s.socket == nil {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.nextID++
	id := strconv.FormatUint(s.nextID, 10)
	params, _ := json.Marshal(map[string]any{"threadId": s.threadID, "limit": 1, "sortDirection": "desc", "itemsView": "full"})
	if err := s.write(ctx, message{ID: json.RawMessage(id), Method: "thread/turns/list", Params: params}); err != nil {
		return false, err
	}
	result, err := s.wait(ctx, req, itemID, id, nil)
	return result == "owned", err
}

func (s *approvalStream) answer(ctx, promptCtx context.Context, req message) error {
	var params approvalParams
	if json.Unmarshal(req.Params, &params) != nil || params.ThreadID != s.threadID || params.TurnID != s.turnID {
		if s.socket == nil {
			return s.decline(ctx, req)
		}
		return nil
	}
	if ok, err := s.owns(ctx, req, params.ItemID); err != nil || !ok {
		return err
	}
	p, ok := parseApproval(req, s.cwd, s.patches[params.ItemID])
	if !ok || promptCtx.Err() != nil {
		return s.decline(ctx, req)
	}
	prompt, cancel := context.WithCancel(promptCtx)
	decision := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		owner := session.Event{SessionID: s.threadID, TurnID: s.turnID}
		decision <- session.AskApproval(prompt, owner, p.info)
	}()
	result, err := s.wait(ctx, req, params.ItemID, "", decision)
	cancel()
	<-done
	if err != nil || result == "" {
		return err
	}
	// A second client may have steered this turn while the user was reading.
	// Recheck before either granting or declining on a shared connection.
	if owned, err := s.owns(ctx, req, params.ItemID); err != nil || !owned {
		return err
	}
	grant := p.grant(result)
	if grant == nil || promptCtx.Err() != nil || s.stop.sent.Load() || (req.Method == fileApproval && s.patches[params.ItemID] == "") {
		return s.decline(ctx, req)
	}
	return s.write(promptCtx, message{ID: req.ID, Result: grant})
}
