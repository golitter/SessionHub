// Package bridge defines the private multiplexed protocol shared by the two
// binaries. Only the listed session operations cross the connection.
package bridge

import (
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	ChunkSize        = 64 << 10
	MaxPath          = 64 << 10
	MaxBody          = 1 << 20
	MaxRequests      = 32
	HeartbeatTimeout = 65 * time.Second
	WriteTimeout     = 10 * time.Second
)

type Frame struct {
	Type        string `json:"type"`
	ID          string `json:"id"`
	Method      string `json:"method,omitempty"`
	Path        string `json:"path,omitempty"`
	Status      int    `json:"status,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	Data        []byte `json:"data,omitempty"`
}

var idPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidToken(token string) bool {
	return len(token) >= 32 && strings.IndexFunc(token, func(r rune) bool { return r < '!' || r > '~' }) < 0
}

// These limits leave room in a 2 MiB text frame for JSON escaping and base64.
func ValidRequest(method, path string, body []byte) bool {
	return len(path) <= MaxPath && len(body) <= MaxBody && (method != "GET" || len(body) == 0) && Allowed(method, path)
}

// Output requests carry a single opaque handle, never a filesystem path.
var fileQuery = regexp.MustCompile("^id=[0-9a-f]{64}$")

func ValidFileQuery(raw string) bool { return fileQuery.MatchString(raw) }

func Allowed(method, path string) bool {
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || strings.Contains(path, "#") || !strings.HasPrefix(path, "/api/v1/") {
		return false
	}
	if method == "POST" && (u.ForceQuery || u.RawQuery != "") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/api/v1/"), "/")
	if len(parts) == 1 {
		return method == "GET" && (parts[0] == "projects" || parts[0] == "sessions")
	}
	if len(parts) != 3 {
		return false
	}
	id, err := url.PathUnescape(parts[1])
	if err != nil || strings.TrimSpace(id) == "" || id == "." || id == ".." {
		return false
	}
	if parts[2] == "images" {
		return method == "POST" && (parts[0] == "sessions" || parts[0] == "projects")
	}
	switch parts[0] {
	case "projects":
		return method == "POST" && parts[2] == "sessions"
	case "sessions":
		if parts[2] == "files" {
			return method == "GET" && ValidFileQuery(u.RawQuery)
		}
		return method == "GET" && parts[2] == "history" || method == "POST" && (parts[2] == "messages" || parts[2] == "queue" || parts[2] == "stop" || parts[2] == "approval")
	}
	return false
}
