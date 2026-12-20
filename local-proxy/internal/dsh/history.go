package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type record struct {
	Event struct {
		Seq             int64           `json:"seq"`
		Time            int64           `json:"time"`
		SourceEventSeqs []int64         `json:"sourceEventSeqs"`
		Type            string          `json:"type"`
		Data            json.RawMessage `json:"data"`
	} `json:"event"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
	ref  *imageRef
}

type message struct {
	Content []struct {
		Type       string          `json:"type"`
		Text       string          `json:"text"`
		Attachment json.RawMessage `json:"attachment"`
	} `json:"content"`
	Source struct {
		Kind  string `json:"kind"`
		RPCID string `json:"rpcId"`
	} `json:"source"`
}

func (m message) text() string {
	var text strings.Builder
	for _, b := range m.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	return text.String()
}

type item struct {
	seq       int64
	Type      string  `json:"type"`
	RequestID string  `json:"requestId,omitempty"`
	Content   []block `json:"content,omitempty"`
	Text      string  `json:"text,omitempty"`
}

type turn struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
	Items     []item `json:"items"`
	start     int64
	last      int64
	tools     toolLog
}

func (parents *subagentParents) historyAddress(id string) map[string]string {
	if parents != nil {
		if parent, child := (*parents)[id]; child {
			if parent == "" {
				return nil
			}
			return map[string]string{
				"kind": "subagent", "parentSessionId": parent, "childSessionId": id, "mode": "unknown",
			}
		}
	}
	return map[string]string{"kind": "session", "sessionId": id}
}

// Walk newest first, retaining an unfinished turn across Host pages. DSH
// pages count messages (including injected context), not conversation turns.
func (a *Adapter) walkTurns(ctx context.Context, id, cursor string, includeInherited, includeActivity bool, visit func(turn) bool) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: the session ID is required", session.ErrInvalid)
	}
	address := a.parents.Load().historyAddress(id)
	request := map[string]any{"address": address, "maxMessages": 50}
	var before int64
	if cursor != "" {
		seq, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || seq <= 0 {
			return fmt.Errorf("%w: invalid DSH history cursor", session.ErrInvalid)
		}
		before = seq
	}
	var current turn
	for {
		if address == nil {
			return session.ErrSubagentUnavailable
		}
		if before > 0 {
			request["beforeSeq"] = before
		}
		var page struct {
			Records []record `json:"records"`
			HasMore bool     `json:"hasMore"`
		}
		if err := a.call(ctx, "session/events", request, &page); err != nil {
			// CLI history can run before any list request. Retry this read
			// only when DSH itself confirms the child and its direct parent.
			if !includeInherited || address["kind"] != "session" || !errors.Is(err, session.ErrBusy) {
				return err
			}
			_, parents, listErr := a.summaries(ctx)
			if listErr != nil {
				return err
			}
			address = parents.historyAddress(id)
			if address["kind"] == "session" {
				return err
			}
			request["address"] = address
			continue
		}
		if page.Records == nil {
			return errors.New("DSH omitted history records")
		}
		for i := len(page.Records) - 1; i >= 0; i-- {
			e := page.Records[i].Event
			if e.Seq < 0 || (before > 0 && e.Seq >= before) {
				return errors.New("DSH history did not move backwards")
			}
			before = e.Seq
			if current.last == 0 {
				current.last = e.Seq
			}
			switch e.Type {
			case "tool/call", "tool/result":
				if includeActivity && len(current.tools) < maxToolChanges {
					if change, ok := parseToolChange(page.Records[i]); ok {
						current.tools = append(current.tools, change)
					}
				}
			case "session/end-seed":
				// DSH copies the parent's history into a fork but does not
				// count its request IDs as receipts in the new session.
				if !includeInherited {
					var marker struct {
						Inherited bool `json:"inherited"`
					}
					if err := json.Unmarshal(e.Data, &marker); err != nil {
						return err
					}
					if marker.Inherited {
						return nil
					}
				}
			case "turn/end":
				var data struct {
					Reason struct {
						Kind  string `json:"kind"`
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					} `json:"reason"`
				}
				if err := json.Unmarshal(e.Data, &data); err != nil {
					return err
				}
				current.Status = data.Reason.Kind
				if current.Status == "error" {
					current.ErrorCode = data.Reason.Error.Code
				}
			case "assistant/message":
				var data struct {
					Message message `json:"message"`
				}
				if err := json.Unmarshal(e.Data, &data); err != nil {
					return err
				}
				if text := data.Message.text(); text != "" {
					current.Items = append(current.Items, item{Type: "agentMessage", Text: text})
				}
			case "user/message":
				var msg message
				if err := json.Unmarshal(e.Data, &msg); err != nil {
					return err
				}
				// System reminders, tool output and time context also use user/message.
				if msg.Source.Kind == "user" {
					current.Items = append(current.Items, item{seq: e.Seq, Type: "userMessage", RequestID: msg.Source.RPCID, Content: msg.userContent()})
				}
			case "turn/start":
				if len(current.Items) != 0 {
					slices.Reverse(current.Items)
					current.start = e.Seq
					current.ID = "dsh-" + strconv.FormatInt(e.Seq, 10)
					if current.Status == "" {
						current.Status = "inProgress"
					}
					slices.Reverse(current.tools)
					if !visit(current) {
						return nil
					}
				}
				current = turn{}
			}
		}
		if !page.HasMore {
			return nil
		}
		if len(page.Records) == 0 || before == 0 {
			return errors.New("DSH returned an invalid history cursor")
		}
	}
}

func (a *Adapter) ReadSessionHistory(ctx context.Context, id string, page session.PageOptions) (session.HistoryPage, error) {
	result := session.HistoryPage{SessionID: id, Turns: []json.RawMessage{}}
	var last int64
	var encodeErr error
	var budget imageBudget
	err := a.walkTurns(ctx, id, page.Cursor, true, page.IncludeActivity, func(t turn) bool {
		if page.Limit > 0 && len(result.Turns) == page.Limit {
			next := strconv.FormatInt(last, 10)
			result.NextCursor = &next
			return false
		}
		if !page.OmitImages {
			a.resolveImages(ctx, id, t, &budget)
		}
		var entry any = t
		if page.IncludeActivity {
			entry = struct {
				turn
				Activities []session.Activity `json:"activities"`
			}{t, t.tools.activities(t.Status)}
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			encodeErr = err
			return false
		}
		result.Turns = append(result.Turns, raw)
		last = t.start
		return true
	})
	if err = errors.Join(err, encodeErr); err != nil || !page.IncludeModel || len(result.Turns) == 0 {
		return result, err
	}
	// Older sessions may only have a cached summary. Enrich the opened
	// conversation without making its messages depend on the projection.
	lookup, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var projection projections
	if a.call(lookup, "session/projections", map[string]string{"sessionId": id}, &projection) == nil {
		used := projection.Values.ModelSelection.LastUsed
		result.ModelProvider = used.Provider
		result.Model = used.Model
		result.ReasoningEffort = used.ReasoningEffort
		result.ModelSeq = projection.modelSeq()
	}
	return result, nil
}
