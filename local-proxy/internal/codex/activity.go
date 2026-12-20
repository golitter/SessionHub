package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

// thread/list has live status only for loaded threads. In particular,
// notLoaded says nothing about a turn running on a different App Server.
func (t thread) runStatus() string {
	switch t.Status.Type {
	case "active":
		if slices.Contains(t.Status.ActiveFlags, "waitingOnApproval") {
			return "approval"
		}
		if slices.Contains(t.Status.ActiveFlags, "waitingOnUserInput") {
			return "waiting"
		}
		return "running"
	case "idle":
		return "idle"
	case "systemError":
		return "failed"
	default:
		return ""
	}
}

// Decode only the fields needed to classify a tool call. Neither a tool's
// display name nor the raw native item ID is suitable for a browser label.
type activityItem struct {
	ID, Type, Status, Source, Command, Tool string
	DurationMS                              int64
	CommandActions                          []struct{ Type, Path string }
	Changes                                 []struct{ Path string }
}

func activityEvent(msg message, sessionID, turnID string) (session.Event, bool) {
	var payload struct{ Item activityItem }
	if json.Unmarshal(msg.Params, &payload) != nil {
		return session.Event{}, false
	}
	activity, ok := payload.Item.activity(turnID, msg.Method, "")
	if !ok {
		return session.Event{}, false
	}
	return session.Event{Type: "turn.activity", SessionID: sessionID, TurnID: turnID, Activity: &activity}, true
}

func (item activityItem) activity(turnID, method, turnStatus string) (session.Activity, bool) {
	if turnID == "" || item.ID == "" {
		return session.Activity{}, false
	}
	kind, label := item.summary()
	if kind == "" {
		return session.Activity{}, false
	}
	status := item.status(method, turnStatus)
	if status == "" {
		return session.Activity{}, false
	}
	// Use the same opaque key for start, completion and history. Native call
	// IDs can be model-supplied and should not carry arbitrary text to the UI.
	digest := sha256.Sum256([]byte(turnID + "\x00" + item.ID))
	a := session.Activity{ID: hex.EncodeToString(digest[:16]), Kind: kind, Label: label, Status: status}
	if status != "running" && item.DurationMS > 0 {
		a.DurationMS = item.DurationMS
	}
	return a, true
}

func (i activityItem) status(method, turnStatus string) string {
	switch i.Status {
	case "completed", "failed":
		return i.Status
	case "declined", "interrupted":
		return "stopped"
	case "inProgress":
		if turnStatus == "interrupted" {
			return "stopped"
		}
		if turnStatus == "failed" {
			return "failed"
		}
		if method == "item/completed" || turnStatus == "completed" {
			return ""
		}
		return "running"
	case "":
		// Search and image-view items have lifecycle notifications but no status.
		if method == "item/started" {
			return "running"
		}
		if method == "item/completed" || (turnStatus == "completed" && (i.Type == "webSearch" || i.Type == "imageView")) {
			return "completed"
		}
	}
	return ""
}

func (i activityItem) summary() (string, string) {
	switch i.Type {
	case "commandExecution":
		if i.Source == "userShell" {
			return "", ""
		}
		if len(i.CommandActions) == 1 {
			action := i.CommandActions[0]
			switch action.Type {
			case "read":
				return "file", fileLabel("读取", action.Path)
			case "search":
				return "search", "搜索文件"
			case "listFiles":
				return "file", "列出文件"
			}
		}
		return "command", commandLabel(i.Command)
	case "fileChange":
		if len(i.Changes) == 1 {
			return "file", fileLabel("修改", i.Changes[0].Path)
		}
		return "file", "修改文件"
	case "webSearch":
		return "search", "搜索网页"
	case "imageView":
		return "file", "查看图片"
	case "imageGeneration":
		return "tool", "生成图片"
	case "mcpToolCall":
		return "tool", "调用 MCP 工具"
	case "dynamicToolCall":
		return "tool", "调用工具"
	case "collabAgentToolCall":
		switch i.Tool {
		case "spawnAgent":
			return "tool", "启动子助手"
		case "wait":
			return "tool", "等待子助手"
		case "closeAgent", "interruptAgent":
			return "tool", "停止子助手"
		default:
			return "tool", "协作调用"
		}
	}
	return "", ""
}

// Only name a known executable in the first position, including the shell
// wrapper used by Codex. Never interpolate arguments or a parsed subcommand.
var commandPrefix = regexp.MustCompile(`^\s*(?:(?:/bin/|/usr/bin/)?(?:ba|z)?sh\s+-l?c\s+['"]?)?(?:/usr/bin/|/bin/)?([a-z][a-z0-9]*)(?:\s|$|['"])`)

func commandLabel(command string) string {
	if match := commandPrefix.FindStringSubmatch(command); match != nil {
		switch match[1] {
		case "git", "go", "gofmt", "rg", "grep", "ls", "cat", "find", "sed", "awk", "head", "tail", "wc", "diff",
			"make", "cargo", "rustc", "python", "python3", "pytest", "node", "npm", "pnpm", "yarn", "npx", "tsc",
			"docker", "curl", "tar", "mkdir", "cp", "mv", "rm", "chmod", "touch":
			return "运行 " + match[1]
		}
	}
	return "运行命令"
}

var (
	ordinaryName  = regexp.MustCompile(`^[A-Za-z0-9\p{Han}][A-Za-z0-9\p{Han}_.-]*$`)
	sensitiveName = regexp.MustCompile(`(?i)(secret|token|password|passwd|credential|cookie|private|key|密钥|密码|令牌|证书|凭据|[.]pem$|auth|id_rsa|id_ed25519|^sk[-_]|^gh[pousr]_|^akia|[a-z0-9]{24})`)
)

func fileLabel(action, raw string) string {
	fallback := action + "文件"
	raw = strings.ReplaceAll(raw, `\`, "/")
	if len(raw) > 2 && raw[1:3] == ":/" && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) {
		raw = raw[2:]
	}
	if strings.ContainsAny(raw, ":?#%@\n\r\t") || strings.Contains(raw, "//") || strings.HasSuffix(raw, "/") {
		return fallback
	}
	name := path.Base(raw)
	if len(name) > 96 || !ordinaryName.MatchString(name) || sensitiveName.MatchString(name) || strings.Contains(name, "..") {
		return fallback
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".go", ".mod", ".sum", ".py", ".rs", ".c", ".cc", ".cpp", ".h", ".java", ".js", ".jsx", ".ts", ".tsx", ".vue", ".css", ".html", ".sh", ".sql", ".md", ".txt", ".json", ".toml", ".yaml", ".yml", ".xml", ".pdf":
		return action + " " + name
	}
	switch name {
	case "README", "Makefile", "Dockerfile", "LICENSE":
		return action + " " + name
	}
	return fallback
}

// Rebuild activities from native items, never from a top-level field that
// happens to have the same name. Keep only the most recent distinct calls.
func withActivities(raw json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return raw
	}
	var id, status string
	var items []json.RawMessage
	_ = json.Unmarshal(fields["id"], &id)
	_ = json.Unmarshal(fields["status"], &status)
	_ = json.Unmarshal(fields["items"], &items)
	activities := make([]session.Activity, 0, min(len(items), 32))
	seen := make(map[string]bool)
	for j := len(items) - 1; j >= 0 && len(activities) < 32; j-- {
		var item activityItem
		if json.Unmarshal(items[j], &item) != nil {
			continue
		}
		if a, ok := item.activity(id, "", status); ok && !seen[a.ID] {
			activities = append(activities, a)
			seen[a.ID] = true
		}
	}
	slices.Reverse(activities)
	for key := range fields {
		if strings.EqualFold(key, "activities") {
			delete(fields, key)
		}
	}
	fields["activities"], _ = json.Marshal(activities)
	result, _ := json.Marshal(fields)
	return result
}
