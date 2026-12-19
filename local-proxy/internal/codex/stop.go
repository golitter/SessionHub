package codex

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// All normal calls have numeric IDs. Keep one reader on this operation's
// connection while turn/interrupt and the turn notifications race.
const (
	interruptID = `"interrupt"`
	checkID     = `"check-interrupt"`
)

type interrupt struct {
	clientID string
	sent     atomic.Bool
	reply    chan message
}

func newInterrupt(shared bool) *interrupt {
	i := &interrupt{reply: make(chan message, 1)}
	if shared {
		var id [16]byte
		if _, err := rand.Read(id[:]); err == nil {
			i.clientID = hex.EncodeToString(id[:])
		}
	}
	return i
}

func (i *interrupt) stop(ctx, turnCtx context.Context, c *client, threadID, turnID string) error {
	if turnCtx.Err() != nil || ctx.Err() != nil || !i.sent.CompareAndSwap(false, true) {
		return session.ErrBusy
	}
	// Another client could start a turn between the idle check and our
	// turn/start, steering our message into an existing turn. Confirm the
	// latest turn has exactly one user message and its client ID is ours.
	if c.socket != nil {
		result, err := i.call(ctx, turnCtx, c, checkID, "thread/turns/list", map[string]any{
			"threadId": threadID, "limit": 1, "sortDirection": "desc", "itemsView": "full",
		})
		if err != nil {
			return err
		}
		if !i.owns(result, turnID) {
			i.sent.Store(false)
			return session.ErrBusy
		}
	}
	result, err := i.call(ctx, turnCtx, c, interruptID, "turn/interrupt", map[string]string{"threadId": threadID, "turnId": turnID})
	if err != nil {
		return err
	}
	var receipt map[string]json.RawMessage
	if json.Unmarshal(result, &receipt) != nil || receipt == nil {
		return errors.New("invalid Codex interrupt receipt")
	}
	return nil
}

func (i *interrupt) owns(result json.RawMessage, turnID string) bool {
	var page pageResult[struct {
		ID, Status string
		Items      []struct{ Type, ClientID string }
	}]
	if i.clientID == "" || json.Unmarshal(result, &page) != nil || len(page.Data) != 1 || page.Data[0].ID != turnID || page.Data[0].Status != "inProgress" {
		return false
	}
	owned := false
	for _, item := range page.Data[0].Items {
		if item.Type == "userMessage" {
			if owned || item.ClientID != i.clientID {
				return false
			}
			owned = true
		}
	}
	return owned
}

func (i *interrupt) call(ctx, turnCtx context.Context, c *client, id, method string, input any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	params, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	// An aborted stop HTTP request must not close the original turn stream.
	writeCtx, cancel := context.WithTimeout(turnCtx, 5*time.Second)
	defer cancel()
	var msg message
	if err := c.write(writeCtx, message{Method: method, ID: json.RawMessage(id), Params: params}); err != nil {
		// The native reader can receive the acknowledgement and the
		// terminal event before the writer resumes. Preserve that receipt.
		select {
		case msg = <-i.reply:
		default:
			return nil, err
		}
	} else {
		select {
		case msg = <-i.reply:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if string(msg.ID) != id || msg.Error != nil {
		return nil, errors.New("Codex did not confirm interruption")
	}
	return msg.Result, nil
}

func (i *interrupt) receive(msg message) bool {
	if msg.Method != "" || (string(msg.ID) != interruptID && string(msg.ID) != checkID) {
		return false
	}
	if i.sent.Load() {
		select {
		case i.reply <- msg:
		default:
		}
	}
	return true
}
