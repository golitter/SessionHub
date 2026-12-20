package dsh

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

const (
	maxActivities = 32
	// Allow interleaved calls and results without retaining a long turn.
	maxToolChanges = 4 * maxActivities
)

// A name is displayed only if it looks like an ordinary project file.
// Never interpolate a shell token, directory, URL, query or tool description.
var projectFile = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,39}\.(go|mod|sum|js|jsx|ts|tsx|vue|css|html|py|java|c|cpp|h|rs|sh|sql|md|txt|toml|yaml|yml|json|xml|pdf|png|jpg|svg)$`)
var sensitiveName = regexp.MustCompile(`(?i)secret|password|passwd|token|credential|cookie|auth|key|[a-z0-9]{24}`)

func fileLabel(action, name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	base := path.Base(name)
	if strings.HasSuffix(name, "/") || strings.ContainsAny(name, "@?#%\r\n\x00") || strings.Contains(name, "://") || !projectFile.MatchString(base) || sensitiveName.MatchString(base) {
		return action + "文件"
	}
	return action + " " + base
}

func toolLabel(name, arguments string) (kind, label string) {
	var args struct {
		Command  string
		FilePath string `json:"file_path"`
	}
	switch name {
	case "bash", "pwsh":
		if json.Unmarshal([]byte(arguments), &args) == nil {
			cmd, _, _ := strings.Cut(strings.TrimSpace(args.Command), " ")
			switch cmd {
			case "git", "go", "npm", "npx", "node", "pnpm", "yarn", "cargo", "python", "python3", "pytest", "make", "cmake", "ls", "pwd", "cat", "rg", "grep", "find", "gofmt", "goimports":
				return "command", "运行 " + cmd
			}
		}
		return "command", "运行命令"
	case "read", "read_image", "write", "edit":
		action := "读取"
		if name == "write" || name == "edit" {
			action = "修改"
		}
		if json.Unmarshal([]byte(arguments), &args) != nil {
			return "file", action + "文件"
		}
		return "file", fileLabel(action, args.FilePath)
	case "apply_patch":
		return "file", "修改文件"
	case "grep", "glob":
		return "search", "搜索项目"
	case "web_search", "web_fetch":
		return "search", "查阅网页"
	case "ask_user_question":
		return "tool", "询问用户"
	default:
		return "tool", "使用工具"
	}
}

// Keep just the pairing fields and sanitized label. The native callId can
// originate with the model, so the public ID uses the host log sequence.
type toolChange struct {
	seq, when, source int64
	callID            string
	activity          session.Activity
}

func parseToolChange(r record) (toolChange, bool) {
	e := r.Event
	change := toolChange{seq: e.Seq, when: e.Time}
	switch e.Type {
	case "tool/call":
		var call struct{ CallID, Name, Arguments string }
		if json.Unmarshal(e.Data, &call) != nil || call.CallID == "" || call.Name == "" {
			return change, false
		}
		change.callID = call.CallID
		change.activity.ID = "dsh-tool-" + strconv.FormatInt(e.Seq, 10)
		change.activity.Kind, change.activity.Label = toolLabel(call.Name, call.Arguments)
		change.activity.Status = "running"
	case "tool/result":
		var result struct {
			Message struct {
				ToolCallID string
				IsError    *bool
			}
			Error struct{ Code string }
		}
		if json.Unmarshal(e.Data, &result) != nil || result.Message.ToolCallID == "" || result.Message.IsError == nil {
			return change, false
		}
		change.callID = result.Message.ToolCallID
		if len(e.SourceEventSeqs) > 1 {
			return change, false
		}
		if len(e.SourceEventSeqs) == 1 {
			change.source = e.SourceEventSeqs[0]
		}
		switch {
		case result.Error.Code == "ABORTED" || result.Error.Code == "ABORTED_BEFORE_DISPATCH":
			change.activity.Status = "stopped"
		case *result.Message.IsError:
			change.activity.Status = "failed"
		default:
			change.activity.Status = "completed"
		}
	default:
		return change, false
	}
	return change, true
}

type toolLog []toolChange

// Both the backwards history walk and forwards activity poll end up with
// chronological changes. A result updates its call rather than adding a row.
func (log toolLog) activities(status string) []session.Activity {
	var calls []toolChange
	for _, change := range log {
		if change.activity.ID != "" {
			calls = append(calls, change)
			continue
		}
		for i := len(calls) - 1; i >= 0; i-- {
			c := &calls[i]
			if c.callID != change.callID || change.source != 0 && change.source != c.seq {
				continue
			}
			c.activity.Status = change.activity.Status
			if c.when > 0 && change.when > c.when {
				c.activity.DurationMS = change.when - c.when
			}
			break
		}
	}
	out := make([]session.Activity, 0, min(len(calls), maxActivities))
	for _, call := range calls[max(0, len(calls)-maxActivities):] {
		a := call.activity
		if a.Status == "running" {
			switch status {
			case "aborted":
				a.Status = "stopped"
			case "error":
				a.Status = "failed"
			case "completed":
				continue // no native result to report
			}
		}
		out = append(out, a)
	}
	return out
}
