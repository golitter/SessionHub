package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type approvalOwner struct{ sessionID, turnID, requestID string }

func approvalIdentity(e session.Event) approvalOwner {
	return approvalOwner{e.SessionID, e.TurnID, e.RequestID}
}

func (o approvalOwner) matches(e session.Event) bool {
	return o.sessionID != "" && (o.turnID == "") != (o.requestID == "") && o == approvalIdentity(e)
}

type pendingApproval struct {
	owner     approvalOwner
	token     string
	allowTurn bool
	ctx       context.Context
	answer    chan string
}

// Only the originating response stream receives this one-shot capability.
// The adapter owns the operation; the HTTP client supplies just a decision.
func (a *api) requestApproval(ctx context.Context, o approvalOwner, info session.Approval, emit func(session.Event) error) string {
	if info.AllowTurn != (info.Kind == "permissions") || (info.AllowTurn && o.turnID == "") ||
		ctx.Err() != nil || strings.TrimSpace(info.Detail) == "" || strings.TrimSpace(info.Title) == "" ||
		(info.Kind != "file" && info.Kind != "command" && info.Kind != "permissions") || len(info.Detail)+len(info.Title)+len(info.Cwd)+len(info.Reason) > 128<<10 {
		return "decline"
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "decline"
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	info.TimeoutSeconds = int((time.Until(deadline) + time.Second - 1) / time.Second)
	if info.TimeoutSeconds <= 0 {
		return "decline"
	}
	p := &pendingApproval{
		owner: o, token: hex.EncodeToString(secret[:]), allowTurn: info.AllowTurn,
		ctx: ctx, answer: make(chan string, 1),
	}
	a.mu.Lock()
	stop := a.stops[o.sessionID]
	if !a.active[o.sessionID] || a.approvals[o.sessionID] != nil || (stop != nil && stop.done != nil) {
		a.mu.Unlock()
		return "decline"
	}
	a.approvals[o.sessionID] = p
	a.mu.Unlock()
	e := session.Event{Type: "approval.requested", SessionID: o.sessionID, TurnID: o.turnID, RequestID: o.requestID, Approval: &info, ApprovalToken: p.token}
	decision := "decline"
	err := emit(e)
	if err == nil {
		select {
		case decision = <-p.answer:
		case <-ctx.Done():
		}
	}
	a.mu.Lock()
	if a.approvals[o.sessionID] == p {
		delete(a.approvals, o.sessionID)
	}
	a.mu.Unlock()
	if err != nil {
		return "decline"
	}
	e.Type, e.Approval = "approval.resolved", nil
	if emit(e) != nil || ctx.Err() != nil {
		return "decline"
	}
	return decision
}

func (a *api) approve(w http.ResponseWriter, r *http.Request) {
	if !jsonContent(r) {
		writeError(w, 415, "use Content-Type: application/json")
		return
	}
	body, ok := approvalFields(http.MaxBytesReader(w, r.Body, 4096))
	decision, token := body["decision"], body["approvalToken"]
	owner := approvalOwner{r.PathValue("id"), body["turnId"], body["requestId"]}
	if !ok || r.URL.RawQuery != "" || r.URL.ForceQuery || len(token) != 64 || (owner.turnID == "") == (owner.requestID == "") ||
		(decision != "accept" && decision != "decline" && decision != "turn") {
		writeError(w, 400, "provide one approval token, turn or request ID and decision")
		return
	}
	id := owner.sessionID
	a.mu.Lock()
	p := a.approvals[id]
	if p == nil || p.ctx.Err() != nil || p.token != token || p.owner != owner ||
		(decision == "turn" && !p.allowTurn) || (decision == "accept" && p.allowTurn) || r.Context().Err() != nil {
		a.mu.Unlock()
		writeError(w, 409, "审批已失效或不属于当前请求，请等待助手返回结果。")
		return
	}
	delete(a.approvals, id)
	p.answer <- decision
	a.mu.Unlock()
	writeJSON(w, 202, map[string]any{"sessionId": id, "accepted": true})
}

// A grant must have one unambiguous meaning. Struct unmarshalling would
// silently accept duplicate names, case variants and null string fields.
func approvalFields(r io.Reader) (map[string]string, bool) {
	dec := json.NewDecoder(r)
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]string, 4)
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, false
		}
		switch key {
		case "turnId", "requestId", "approvalToken", "decision":
		default:
			return nil, false
		}
		name := key.(string)
		value, err := dec.Token()
		text, ok := value.(string)
		if _, duplicate := fields[name]; duplicate || err != nil || !ok {
			return nil, false
		}
		fields[name] = text
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err := dec.Token()
	return fields, err == io.EOF
}
