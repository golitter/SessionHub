package dsh

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// Wait only for the original accepted request, with no HTTP emitter or
// approval authority. Stop when it completes or this Host is closed.
func (a *Adapter) declineDetached(id, requestID, text string, images []session.Image) {
	ctx, cancel := context.WithTimeout(a.lifetime, 5*time.Minute)
	defer cancel()
	ctx = session.WithImages(session.WithApprovalHandler(ctx, nil), images)
	_, _ = a.waitForTurn(ctx, id, requestID, text, true, nil)
}

// The waterfall eventId is a delivery identifier, not the approval/asked
// audit ID. Correlate through the still-open call in the owned turn. The
// model-supplied justification alone is never a description of the action.
type approvalAudit struct {
	event   remoteEvent
	decided map[string]bool
	asked   string
	args    string
	invalid bool
}

// Records arrive in descending sequence order, only after the user prompt.
func (audit *approvalAudit) observe(r record) {
	req := audit.event.Request
	e := r.Event
	switch e.Type {
	case "approval/decided":
		var decision struct{ ID string }
		if json.Unmarshal(e.Data, &decision) != nil || decision.ID == "" {
			audit.invalid = true
			return
		}
		audit.decided[decision.ID] = true
	case "approval/asked":
		var ask struct{ ID, CallID, ToolName, Reason string }
		if json.Unmarshal(e.Data, &ask) != nil {
			audit.invalid = true
			return
		}
		if ask.CallID == req.CallID && !audit.decided[ask.ID] {
			if ask.ID == "" || ask.ToolName != req.ToolName || ask.Reason != req.Reason || audit.asked != "" {
				audit.invalid = true
			}
			audit.asked = ask.ID
		}
	case "tool/result":
		var result struct{ Message struct{ ToolCallID string } }
		if json.Unmarshal(e.Data, &result) != nil || result.Message.ToolCallID == req.CallID && audit.args == "" {
			audit.invalid = true
		}
	case "tool/call":
		var call struct{ CallID, Name, Arguments string }
		if json.Unmarshal(e.Data, &call) != nil {
			audit.invalid = true
			return
		}
		if call.CallID == req.CallID {
			if audit.asked == "" || audit.args != "" || call.Name != req.ToolName {
				audit.invalid = true
			}
			audit.args = call.Arguments
		}
	}
}

func (audit *approvalAudit) describe(cwd string) (session.Approval, bool) {
	req := audit.event.Request
	info := session.Approval{Cwd: cwd, Reason: req.Reason}
	var args map[string]any
	decoder := json.NewDecoder(strings.NewReader(audit.args))
	decoder.UseNumber()
	if !filepath.IsAbs(cwd) || !json.Valid([]byte(audit.args)) || decoder.Decode(&args) != nil {
		return info, false
	}
	mode, _ := args["sandbox_permissions"].(string)
	why, _ := args["justification"].(string)
	if strings.TrimSpace(why) == "" || req.Reason != "escalate sandbox to "+mode+": "+why {
		return info, false
	}
	var scope string
	switch mode {
	case "workspace-write":
		scope = "仅此操作可写入工作区及 DSH 允许的目录"
	case "danger-full-access":
		scope = "仅此操作将不受 DSH 文件沙箱限制"
	default:
		return info, false
	}
	switch req.ToolName {
	case "bash", "pwsh":
		if command, _ := args["command"].(string); strings.TrimSpace(command) == "" {
			return info, false
		}
		info.Kind, info.Title = "command", "DSH 请求执行命令"
	case "write", "edit":
		if path, _ := args["file_path"].(string); strings.TrimSpace(path) == "" {
			return info, false
		}
		info.Kind, info.Title = "file", "DSH 请求修改文件"
	default:
		return info, false
	}
	var detail bytes.Buffer
	enc := json.NewEncoder(&detail)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(args) != nil {
		return info, false
	}
	info.Detail = scope + "\n" + req.ToolName + " " + detail.String()
	return info, true
}

func (a *Adapter) resolveApproval(ctx context.Context, id, requestID, text string) error {
	conn, ev, err := a.openApproval(ctx, id)
	if err != nil {
		return err
	}
	defer conn.Close()
	prompt, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go watchApproval(conn, ev.EventID, cancel)

	allow, err := a.decideApproval(prompt, ev, requestID, text)
	if context.Cause(prompt) == errApprovalWithdrawn {
		return nil
	}
	if err != nil {
		return err
	}
	return a.answerApproval(prompt, ev, allow)
}

func (a *Adapter) decideApproval(ctx context.Context, ev remoteEvent, requestID, text string) (bool, error) {
	id := ev.AgentID
	audit := approvalAudit{event: ev, decided: make(map[string]bool)}
	cursor, err := a.ownedTurn(ctx, ctx, id, requestID, text, audit.observe)
	if err != nil {
		return false, err
	}
	if ev.Request.CallID == "" || audit.invalid || audit.asked == "" || audit.args == "" {
		return false, session.ErrBusy
	}
	if err := a.liveTurn(ctx, id, cursor, true); err != nil {
		return false, err
	}
	if !session.ApprovalsEnabled(ctx) {
		return false, nil
	}
	// A working_directory tool may have changed cwd within this turn.
	cwd, err := a.workingDirectory(ctx, id)
	if err != nil {
		return false, nil
	}
	info, ok := audit.describe(cwd)
	owner := session.Event{SessionID: id, RequestID: requestID}
	if !ok {
		return false, nil
	}
	a.approving.Store(id, true)
	defer a.approving.Delete(id)
	if session.AskApproval(ctx, owner, info) != "accept" {
		return false, nil
	}
	// Never grant after a withdrawal, a new prompt, or any log change.
	return ctx.Err() == nil && a.liveTurn(ctx, id, cursor, true) == nil, nil
}
