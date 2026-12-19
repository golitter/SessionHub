package dsh

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// A Host forwards pending requests to every owner stream, including streams
// opened after session/wait reports input-required. Never reply to other
// agents, even with "next": that can settle somebody else's request.
type remoteEvent struct {
	Type, Event, ClientID, EventID, AgentID string
	Request                                 struct{ ToolName, CallID, Reason string }
}

func readRemoteEvent(conn *websocket.Conn) (remoteEvent, error) {
	var frame struct {
		Type, StreamID string
		Value          remoteEvent
	}
	if err := conn.ReadJSON(&frame); err != nil {
		return remoteEvent{}, err
	}
	if frame.StreamID != "approvals" || frame.Type != "item" || frame.Value.Type == "" {
		return remoteEvent{}, errors.New("invalid DSH approval stream")
	}
	return frame.Value, nil
}

func (a *Adapter) openApproval(ctx context.Context, id string) (*websocket.Conn, remoteEvent, error) {
	if a.client.Jar == nil {
		return nil, remoteEvent{}, errors.New("DSH approval requires an authenticated Web Host")
	}
	dialer := websocket.Dialer{Jar: a.client.Jar, HandshakeTimeout: 5 * time.Second}
	url := "ws" + strings.TrimPrefix(a.baseURL, "http") + "/api/remote.mux"
	conn, _, err := dialer.DialContext(ctx, url, http.Header{"Origin": {a.baseURL}})
	if err != nil {
		return nil, remoteEvent{}, err
	}
	conn.SetReadLimit(4 << 20)
	deadline := time.Now().Add(5 * time.Second)
	conn.SetWriteDeadline(deadline)
	conn.SetReadDeadline(deadline)
	ev, err := receiveApproval(conn, id)
	if err != nil {
		conn.Close()
		return nil, remoteEvent{}, err
	}
	conn.SetReadDeadline(time.Time{})
	return conn, ev, nil
}

func receiveApproval(conn *websocket.Conn, id string) (remoteEvent, error) {
	if err := conn.WriteJSON(map[string]any{
		"type": "open", "streamId": "approvals", "endpoint": "$events",
		"payload": map[string]any{"args": struct{}{}},
	}); err != nil {
		return remoteEvent{}, err
	}
	ready, err := readRemoteEvent(conn)
	if err != nil {
		return remoteEvent{}, err
	}
	if ready.Type != "ready" || ready.ClientID == "" {
		return remoteEvent{}, errors.New("DSH approval stream not ready")
	}
	for {
		ev, err := readRemoteEvent(conn)
		if err != nil {
			return remoteEvent{}, err
		}
		if ev.Type == "waterfall" && ev.Event == "approval/request" && ev.AgentID == id && ev.EventID != "" {
			ev.ClientID = ready.ClientID
			return ev, nil
		}
	}
}

var errApprovalWithdrawn = errors.New("DSH withdrew its approval request")

// Keep reading while the synchronous approval handler waits. Native Stop,
// another owner resolving the event, or a lost stream revokes the prompt.
func watchApproval(conn *websocket.Conn, eventID string, cancel context.CancelCauseFunc) {
	for {
		ev, err := readRemoteEvent(conn)
		if err != nil {
			cancel(err)
			return
		}
		if ev.Type == "cancel" && ev.EventID == eventID {
			cancel(errApprovalWithdrawn)
			return
		}
	}
}

func (a *Adapter) answerApproval(ctx context.Context, ev remoteEvent, accept bool) error {
	outcome := "rejected"
	if accept && ctx.Err() == nil {
		outcome = "allowed-once"
	} else {
		// The browser can disappear while a Host is blocked on this event.
		// Only a refusal may outlive its caller.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	}
	return a.call(ctx, "$events/result", map[string]any{
		"clientId": ev.ClientID, "eventId": ev.EventID,
		"outcome": map[string]string{"kind": "result", "value": outcome},
	}, nil)
}
