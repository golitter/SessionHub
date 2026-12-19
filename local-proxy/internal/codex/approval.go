package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"sessionhub/local-proxy/internal/session"
)

const (
	commandApproval    = "item/commandExecution/requestApproval"
	fileApproval       = "item/fileChange/requestApproval"
	permissionApproval = "item/permissions/requestApproval"
)

// Keep the browser's answer separate from the exact native grant. A command
// or patch has a one-shot decision. Codex permission grants have no one-shot
// scope, so only an explicit "turn" may grant those.
type nativeApproval struct {
	info        session.Approval
	permissions json.RawMessage
}

func (p nativeApproval) grant(decision string) json.RawMessage {
	if p.info.Kind == "permissions" {
		if decision == "turn" && len(p.permissions) > 0 {
			return json.RawMessage(`{"permissions":` + string(p.permissions) + `,"scope":"turn"}`)
		}
	} else if decision == "accept" && (p.info.Kind == "command" || p.info.Kind == "file") {
		return json.RawMessage(`{"decision":"accept"}`)
	}
	return nil
}

type approvalParams struct {
	ThreadID, TurnID, ItemID, Reason string
	StartedAtMs                      int64
}

// Some App Servers also send richer policy amendments. Never select an
// amendment, a session-wide grant or a decision not offered by the server.
func offersOnce(choices []json.RawMessage) bool {
	if choices == nil {
		return true
	}
	for _, choice := range choices {
		if string(choice) == `"accept"` {
			return true
		}
	}
	return false
}

func decodeApproval(raw json.RawMessage, dst any) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

// Reject terminal controls and invisible direction changes instead of
// presenting an operation whose displayed order might differ from its source.
func readable(s string) bool {
	for _, r := range s {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == utf8.RuneError) {
			return false
		}
	}
	return true
}

func parseApproval(m message, cwd, patch string) (nativeApproval, bool) {
	var p nativeApproval
	var base approvalParams
	switch m.Method {
	case commandApproval:
		var params struct {
			approvalParams
			AvailableDecisions                            []json.RawMessage
			Command, Cwd, Kind, ApprovalID, EnvironmentID string
			CommandActions                                json.RawMessage
			ProposedExecpolicyAmendment                   json.RawMessage
			ProposedNetworkPolicyAmendments               json.RawMessage
			NetworkApprovalContext                        *struct{ Host, Protocol string }
		}
		if !decodeApproval(m.Params, &params) || !offersOnce(params.AvailableDecisions) ||
			(params.Kind != "" && params.Kind != "command") || !filepath.IsAbs(params.Cwd) || strings.TrimSpace(params.Command) == "" {
			return nativeApproval{}, false
		}
		base = params.approvalParams
		p.info = session.Approval{Kind: "command", Title: "允许 Codex 执行这条命令？", Cwd: params.Cwd, Detail: params.Command}
		if network := params.NetworkApprovalContext; network != nil {
			if strings.TrimSpace(network.Host) == "" || network.Protocol == "" {
				return nativeApproval{}, false
			}
			p.info.Detail += fmt.Sprintf("\n\n网络目标 %q (%q)", network.Host, network.Protocol)
		}
		if params.EnvironmentID != "" {
			p.info.Detail += fmt.Sprintf("\n执行环境 %q", params.EnvironmentID)
		}
	case fileApproval:
		var params struct {
			approvalParams
			GrantRoot *string
		}
		if !decodeApproval(m.Params, &params) || params.GrantRoot != nil || patch == "" || !filepath.IsAbs(cwd) {
			return nativeApproval{}, false
		}
		base = params.approvalParams
		p.info = session.Approval{Kind: "file", Title: "允许 Codex 应用这次文件改动？", Cwd: cwd, Detail: patch}
	case permissionApproval:
		var params struct {
			approvalParams
			Cwd, EnvironmentID string
			Permissions        json.RawMessage
		}
		if !decodeApproval(m.Params, &params) || !filepath.IsAbs(params.Cwd) || !limitedPermissions(params.Permissions) {
			return nativeApproval{}, false
		}
		base = params.approvalParams
		p.permissions = params.Permissions
		var detail bytes.Buffer
		if json.Indent(&detail, p.permissions, "", "  ") != nil {
			return nativeApproval{}, false
		}
		p.info = session.Approval{Kind: "permissions", Title: "允许 Codex 在本轮使用以下权限？", Cwd: params.Cwd, Detail: detail.String(), AllowTurn: true}
		if params.EnvironmentID != "" {
			p.info.Detail += fmt.Sprintf("\n执行环境 %q", params.EnvironmentID)
		}
	default:
		return nativeApproval{}, false
	}
	p.info.Reason = base.Reason
	if base.ThreadID == "" || base.TurnID == "" || base.ItemID == "" || !readable(p.info.Detail) || !readable(p.info.Cwd) || !readable(base.Reason) {
		return nativeApproval{}, false
	}
	return p, true
}

// Accept only concrete filesystem paths and the native network flag. Special
// roots, globs and unknown permission types cannot be safely summarized.
func limitedPermissions(raw json.RawMessage) bool {
	var profile struct {
		Network    *struct{ Enabled bool }
		FileSystem *struct {
			Read, Write []string
			Entries     []struct {
				Access string
				Path   struct{ Type, Path string }
			}
		}
	}
	if !decodeApproval(raw, &profile) {
		return false
	}
	validPath := func(path string) bool {
		return filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Dir(path) != path && !strings.ContainsAny(path, "*?[]\n\t") && readable(path)
	}
	requested := profile.Network != nil && profile.Network.Enabled
	if fs := profile.FileSystem; fs != nil {
		for _, path := range append(fs.Read, fs.Write...) {
			if !validPath(path) {
				return false
			}
			requested = true
		}
		for _, entry := range fs.Entries {
			if (entry.Access != "write" && entry.Access != "read") || entry.Path.Type != "path" || !validPath(entry.Path.Path) {
				return false
			}
			requested = true
		}
	}
	return requested
}

func patchDetail(raw json.RawMessage) string {
	var changes []struct {
		Path string
		Diff *string
		Kind struct {
			Type     string
			MovePath *string `json:"move_path"`
		}
	}
	if !decodeApproval(raw, &changes) {
		return ""
	}
	var out strings.Builder
	for _, change := range changes {
		if change.Path == "" || change.Diff == nil || !readable(change.Path) || (change.Kind.Type != "update" && change.Kind.Type != "add" && change.Kind.Type != "delete") {
			return ""
		}
		fmt.Fprintf(&out, "%s %q", change.Kind.Type, change.Path)
		if move := change.Kind.MovePath; move != nil {
			if *move == "" || change.Kind.Type != "update" || !readable(*move) {
				return ""
			}
			fmt.Fprintf(&out, " → %q", *move)
		}
		fmt.Fprintf(&out, "\n%s\n", *change.Diff)
		if out.Len() > 128<<10 {
			return ""
		}
	}
	return out.String()
}
