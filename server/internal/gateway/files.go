package gateway

import (
	"encoding/base64"
	"net/http"
	"strings"
	"unicode"
)

const maxOutputSize = 10 << 20

// Decode only this envelope. Never forward arbitrary proxy headers, paths or
// additional fields to a browser downloading a file from the shared origin.
type outputFile struct {
	SessionID string `json:"sessionId"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Size      *int   `json:"size"`
	Data      []byte `json:"data"`
}

func (f outputFile) valid() bool {
	if f.Size == nil || f.Data == nil || len(f.Data) != *f.Size || len(f.Data) > maxOutputSize ||
		f.Name == "." || f.Name == ".." || strings.TrimSpace(f.Name) == "" || strings.ContainsAny(f.Name, "/\\") || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 {
		return false
	}
	switch f.Kind {
	case "markdown", "pdf", "code", "text":
		return true
	}
	return false
}

func forwardOutput(w http.ResponseWriter, resp *http.Response, native, global, id string) {
	var file outputFile
	limit := base64.StdEncoding.EncodedLen(maxOutputSize) + (64 << 10)
	if resp.StatusCode != http.StatusOK || !readJSON(resp.Body, int64(limit), &file) || file.SessionID != native || file.ID != id || !file.valid() {
		interrupted(w)
		return
	}
	file.SessionID = global
	writeJSON(w, http.StatusOK, file)
}
