package httpapi

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

var activityID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

func validActivity(a session.Activity) bool {
	switch a.Kind {
	case "command", "file", "tool", "search":
	default:
		return false
	}
	switch a.Status {
	case "running", "completed", "failed", "stopped":
	default:
		return false
	}
	return activityID.MatchString(a.ID) && len(a.Label) <= 160 && strings.TrimSpace(a.Label) != "" && a.DurationMS >= 0
}

// Activity subscribers receive just public text and the outcome. In particular,
// turn/completed may repeat all prior items including tool arguments and output.
func compactEvent(e *session.Event) bool {
	var p struct {
		ThreadID string `json:"threadId,omitempty"`
		TurnID   string `json:"turnId,omitempty"`
		Delta    string `json:"delta,omitempty"`
		Item     *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item,omitempty"`
		Turn *struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		} `json:"turn,omitempty"`
	}
	switch e.Method {
	case "item/agentMessage/delta", "item/completed", "turn/completed":
	default:
		return false
	}
	if json.Unmarshal(e.Params, &p) != nil {
		if !e.Terminal {
			return false
		}
		e.Params = nil
		return true
	}
	if e.Method == "item/completed" && (p.Item == nil || p.Item.Type != "agentMessage") {
		return false
	}
	if e.Method != "item/completed" {
		p.Item = nil
	}
	if e.Method != "item/agentMessage/delta" {
		p.Delta = ""
	}
	if e.Method != "turn/completed" {
		p.Turn = nil
	}
	e.Params, _ = json.Marshal(p)
	return true
}

// A malformed optional field must not make the underlying messages unreadable.
func compactActivities(raw json.RawMessage, images bool) json.RawMessage {
	if images || len(raw) == 0 {
		return nil
	}
	var entries []session.Activity
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	entries = slices.DeleteFunc(entries, func(a session.Activity) bool { return !validActivity(a) })
	if len(entries) == 0 {
		return nil
	}
	out, _ := json.Marshal(entries[max(0, len(entries)-32):])
	return out
}
