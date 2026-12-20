package httpapi

import (
	"context"
	"errors"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type turnSender func(context.Context, func(session.Event) error) error

// The HTTP goroutine alone touches the response writer and grants stop tokens.
// After acceptance the adapter may outlive that connection, but never receives
// another prompt or a new writer. Only the original viewer may answer approvals.
func (a *api) followTurn(parent context.Context, id string, approvals bool, send turnSender, emit func(session.Event) error, interval time.Duration) error {
	viewer, disconnect := context.WithCancel(parent)
	defer disconnect()
	work, cancel := context.WithTimeout(context.WithoutCancel(parent), session.TurnTimeout)
	events := make(chan session.Event)
	ack := make(chan error, 1)
	done := make(chan error, 1)
	go func(target string) {
		var owner approvalOwner
		var result error
		defer func() {
			if recover() != nil {
				result = errors.New("assistant stream failed")
			}
			if owner.sessionID != "" {
				a.mu.Lock()
				delete(a.running, owner.sessionID)
				a.mu.Unlock()
			}
			cancel()
			done <- result
		}()
		forward := func(e session.Event) error {
			select {
			case events <- e:
				return <-ack
			case <-viewer.Done():
				// Continue consuming native events so the assistant can finish and
				// persist its result. An unobserved approval must never be granted.
				if e.Type == "session.created" || e.Type == "approval.requested" || e.Type == "approval.resolved" {
					return viewer.Err()
				}
				return nil
			}
		}
		ctx := work
		if approvals {
			ctx = session.WithApprovalHandler(ctx, func(prompt context.Context, e session.Event, info session.Approval) string {
				if viewer.Err() != nil || !owner.matches(e) {
					return "decline"
				}
				live, end := context.WithCancel(prompt)
				defer end()
				stop := context.AfterFunc(viewer, end)
				defer stop()
				return a.requestApproval(live, owner, info, forward)
			})
		}
		result = send(ctx, func(e session.Event) error {
			if e.Type == "session.created" && target == "" {
				target = e.SessionID
			}
			if e.Type == "turn.accepted" {
				if owner.sessionID != "" || e.SessionID != target || target == "" || (e.TurnID == "") == (e.RequestID == "") {
					return errors.New("invalid turn acknowledgement")
				}
				a.mu.Lock()
				if !a.active[target] || !a.running[target].IsZero() {
					a.mu.Unlock()
					return session.ErrBusy
				}
				owner = approvalIdentity(e)
				a.running[target] = time.Now()
				a.mu.Unlock()
			}
			return forward(e)
		})
	}(id)

	var ticks <-chan time.Time
	var owner approvalOwner
	// The reservation in send/start protects the pre-accept interval. Once
	// accepted, keep the additional running marker until native cleanup ends,
	// even if the relay must release its HTTP request to reconnect.
	detach := func() {
		disconnect()
		if ticks == nil {
			cancel()
			<-done
		}
	}
	terminal := false
	for {
		select {
		case err := <-done:
			return err
		case <-parent.Done():
			detach()
			return parent.Err()
		case <-ticks:
			if terminal {
				continue
			}
			if err := emit(session.Event{Type: "turn.heartbeat", SessionID: owner.sessionID, TurnID: owner.turnID, RequestID: owner.requestID}); err != nil {
				detach()
				return err
			}
		case event := <-events:
			if event.Type == "turn.accepted" {
				owner = approvalIdentity(event)
				timer := time.NewTicker(interval)
				defer timer.Stop()
				ticks = timer.C
			}
			terminal = terminal || event.Terminal
			err := emit(event)
			if err != nil && ticks != nil {
				disconnect()
				if event.Type == "approval.requested" || event.Type == "approval.resolved" {
					ack <- err
				} else {
					ack <- nil
				}
				detach()
				return err
			}
			ack <- err
			if err != nil {
				detach()
				return err
			}
		}
	}
}
