package dsh

import (
	"context"
	"encoding/json"

	"sessionhub/local-proxy/internal/session"
)

type activityProgress struct {
	cursor int64
	tools  toolLog
	sent   map[string]string
}

// A wait cursor covers the entire session. Only extend a previously verified
// prompt across a contiguous tail. Any boundary or gap requires the normal
// receipt check, which also decides whether the turn actually completed.
func (p *activityProgress) advance(ctx context.Context, a *Adapter, id string, cursor int64) bool {
	if p.cursor <= 0 || cursor < p.cursor {
		return false
	}
	if cursor == p.cursor {
		return true
	}
	var page struct{ Records []record }
	request := map[string]any{
		"address":    map[string]string{"kind": "session", "sessionId": id},
		"throughSeq": cursor, "maxMessages": min(cursor-p.cursor, 16),
	}
	if err := a.call(ctx, "session/events", request, &page); err != nil {
		return false
	}
	last := p.cursor
	var changes toolLog
	for _, r := range page.Records {
		e := r.Event
		if e.Seq <= p.cursor {
			continue
		}
		if e.Seq != last+1 || e.Type == "" {
			return false
		}
		last = e.Seq
		switch e.Type {
		case "turn/end", "turn/start", "session/end-seed":
			return false
		case "user/message":
			var msg message
			if json.Unmarshal(e.Data, &msg) != nil || msg.Source.Kind == "" || msg.Source.Kind == "user" {
				return false
			}
		case "tool/call", "tool/result":
			if change, ok := parseToolChange(r); ok {
				changes = append(changes, change)
			}
		}
	}
	if last != cursor {
		return false
	}
	p.tools = append(p.tools, changes...)
	if len(p.tools) > maxToolChanges {
		p.tools = p.tools[len(p.tools)-maxToolChanges:]
	}
	p.cursor = last
	return true
}

func (p *activityProgress) publish(id, requestID string, activities []session.Activity, emit func(session.Event) error) error {
	current := make(map[string]string, len(activities))
	for _, activity := range activities {
		current[activity.ID] = activity.Status
		if p.sent[activity.ID] == activity.Status {
			continue
		}
		if err := emit(session.Event{Type: "turn.activity", SessionID: id, RequestID: requestID, Activity: &activity}); err != nil {
			return err
		}
	}
	p.sent = current
	return nil
}
