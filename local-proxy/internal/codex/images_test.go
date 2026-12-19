package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

const testPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestImageTurnInput(t *testing.T) {
	dir := t.TempDir()
	// A larger data URL verifies that images cross WebSocket frame boundaries.
	images := []session.Image{{DataURL: testPNG}, {DataURL: "data:image/jpeg;base64," + strings.Repeat("AQID", 32<<10)}}
	ctx := session.WithImages(context.Background(), images)
	a := socketAdapter(t, "", func(conn *websocket.Conn, m message) error {
		reply := func(v string) error { return conn.WriteJSON(message{ID: m.ID, Result: json.RawMessage(v)}) }
		switch m.Method {
		case "thread/start", "thread/read", "thread/resume":
			return reply(fmt.Sprintf(`{"thread":{"id":"t","cwd":%q,"status":{"type":"idle"}}}`, dir))
		case "turn/start":
			var params struct {
				ThreadID string
				Input    []struct{ Type, Text, URL string }
			}
			if json.Unmarshal(m.Params, &params) != nil || params.ThreadID != "t" || len(params.Input) != 1+len(images) ||
				params.Input[0].Type != "text" || params.Input[0].Text != "compare" {
				return errors.New("invalid multimodal input")
			}
			for i, img := range images {
				part := params.Input[i+1]
				if part.Type != "image" || part.URL != img.DataURL {
					return fmt.Errorf("wrong image at index %d", i)
				}
			}
			if err := reply(`{"turn":{"id":"turn"}}`); err != nil {
				return err
			}
			return conn.WriteMessage(websocket.TextMessage, []byte(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"turn","status":"completed"}}}`))
		default:
			return fmt.Errorf("unexpected %s", m.Method)
		}
	})
	discard := func(session.Event) error { return nil }
	if err := a.StartSession(ctx, dir, "compare", discard); err != nil {
		t.Fatal(err)
	}
	if err := a.SendSessionMessage(ctx, "t", "compare", discard); err != nil {
		t.Fatal(err)
	}
}

func TestQueueRejectsImageInsteadOfDroppingIt(t *testing.T) {
	ctx := session.WithImages(context.Background(), []session.Image{{DataURL: testPNG}})
	a := Adapter{Executable: "must-not-launch"}
	_, err := a.QueueSessionMessage(ctx, "t", "compare", "queue")
	if !errors.Is(err, session.ErrQueueUnsupported) {
		t.Fatalf("unexpected queue result: %v", err)
	}
}

func TestImageHistoryShrinksPageUsingNativeCursor(t *testing.T) {
	turn := `{"id":"t1","items":[{"type":"userMessage","content":[{"type":"image","url":"` + testPNG + `"}]}]}`
	a := socketAdapter(t, "", func(conn *websocket.Conn, m message) error {
		var params struct {
			Cursor string
			Limit  int
		}
		if m.Method != "thread/turns/list" || json.Unmarshal(m.Params, &params) != nil || params.Cursor != "same-start" {
			return errors.New("changed the original history request")
		}
		var result string
		switch params.Limit {
		case 2:
			result = `{"data":[` + turn + `,{"id":"t2"}],"nextCursor":"would-skip-t2"}`
		case 1:
			result = `{"data":[` + turn + `],"nextCursor":"starts-at-t2"}`
		default:
			return fmt.Errorf("unexpected history limit %d", params.Limit)
		}
		return conn.WriteJSON(message{ID: m.ID, Result: json.RawMessage(result)})
	})
	ctx := context.Background()
	c, err := a.open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	// One oversized turn must remain readable and carry its own native cursor.
	page, err := c.readHistory(ctx, "t", session.PageOptions{Limit: 2, Cursor: "same-start"}, len(turn)-1)
	if err != nil || len(page.Turns) != 1 || string(page.Turns[0]) != turn || page.NextCursor == nil || *page.NextCursor != "starts-at-t2" {
		t.Fatalf("invalid resized history page: %#v, %v", page, err)
	}
}
