package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sessionhub/local-proxy/internal/session"
)

type stopWriter func()

func (write stopWriter) Write(p []byte) (int, error) {
	write()
	return len(p), nil
}
func (stopWriter) Close() error { return nil }

func TestStopKeepsReceiptWhenTurnEndsDuringWrite(t *testing.T) {
	turnCtx, end := context.WithCancel(context.Background())
	defer end()
	stop := newInterrupt(false)
	connection := &client{cancel: end, stdin: stopWriter(func() {
		stop.receive(message{ID: json.RawMessage(interruptID), Result: json.RawMessage("{}")})
		end()
	})}
	if err := stop.stop(context.Background(), turnCtx, connection, "t", "u"); err != nil {
		t.Fatalf("lost confirmed stop when terminal event followed immediately: %v", err)
	}
}

func TestStopUsesOriginalCodexConnection(t *testing.T) {
	for _, mode := range []string{"ack", "terminal-first", "refused", "steered", "switched"} {
		t.Run(mode, func(t *testing.T) {
			var owner *websocket.Conn
			var start struct{ ClientUserMessageID string }
			foreign := mode == "steered" || mode == "switched"
			a := socketAdapter(t, "", func(conn *websocket.Conn, m message) error {
				reply := func(value string) error { return conn.WriteJSON(message{ID: m.ID, Result: json.RawMessage(value)}) }
				switch m.Method {
				case "thread/read", "thread/resume":
					return reply(`{"thread":{"id":"s","status":{"type":"idle"}}}`)
				case "turn/start":
					owner = conn
					if json.Unmarshal(m.Params, &start) != nil || start.ClientUserMessageID == "" {
						return errors.New("missing unique client message ID")
					}
					return reply(`{"turn":{"id":"mine","status":"inProgress"}}`)
				case "thread/turns/list":
					if conn != owner || !strings.Contains(string(m.Params), `"threadId":"s"`) {
						return fmt.Errorf("wrong check target %s", m.Params)
					}
					turn := "mine"
					items := fmt.Sprintf(`{"type":"userMessage","clientId":%q}`, start.ClientUserMessageID)
					if mode == "steered" {
						items = `{"type":"userMessage","clientId":"desktop"},` + items
					} else if mode == "switched" {
						turn = "next"
					}
					if err := reply(fmt.Sprintf(`{"data":[{"id":%q,"status":"inProgress","items":[%s]}]}`, turn, items)); err != nil || !foreign {
						return err
					}
					return conn.WriteJSON(message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"s","turn":{"id":"mine","status":"completed"}}`)})
				case "turn/interrupt":
					if foreign {
						return errors.New("interrupted an unowned turn")
					}
					if conn != owner || string(m.Params) != `{"threadId":"s","turnId":"mine"}` {
						return fmt.Errorf("wrong stop target %s", m.Params)
					}
					if err := conn.WriteJSON(message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"s","turn":{"id":"other","status":"interrupted"}}`)}); err != nil {
						return err
					}
					status := "interrupted"
					if mode == "refused" {
						if err := conn.WriteJSON(message{ID: m.ID, Error: &rpcError{Message: "denied"}}); err != nil {
							return err
						}
						status = "completed"
					} else if mode == "ack" {
						if err := reply("{}"); err != nil {
							return err
						}
					}
					return conn.WriteJSON(message{Method: "turn/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":"s","turn":{"id":"mine","status":%q}}`, status))})
				}
				return fmt.Errorf("unexpected RPC %s", m.Method)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			accepted := make(chan session.Event, 1)
			done := make(chan error, 1)
			go func() {
				done <- a.SendSessionMessage(ctx, "s", "hello", func(e session.Event) error {
					if e.Type == "turn.accepted" {
						accepted <- e
					}
					if strings.Contains(string(e.Params), "other") {
						return errors.New("wrong turn was forwarded")
					}
					return nil
				})
			}()
			var e session.Event
			select {
			case e = <-accepted:
			case err := <-done:
				t.Fatalf("no acceptance %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if e.Stop == nil {
				t.Fatal("missing stop handle")
			}
			if err := e.Stop(ctx); (err != nil) != (mode == "refused" || foreign) {
				t.Fatalf("interrupt result %v", err)
			}
			err := <-done
			wantInterrupted := !foreign && mode != "refused"
			if !wantInterrupted && err != nil || wantInterrupted && (err == nil || !strings.Contains(err.Error(), "interrupted")) {
				t.Fatalf("turn result %v", err)
			}
			if err := e.Stop(ctx); !errors.Is(err, session.ErrBusy) {
				t.Errorf("late stop %v", err)
			}
		})
	}
}
