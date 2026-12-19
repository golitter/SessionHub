package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

func TestHistoryMessageViewPreservesReceiptsWithoutToolOutput(t *testing.T) {
	cursor := "next"
	turn := json.RawMessage(`{"id":"t1","status":"interrupted","completedAt":123,"error":{"message":"stopped"},
		"items":[{"type":"commandExecution","aggregatedOutput":"very large output"},
			{"type":"userMessage","requestId":"d1","clientId":"c1","content":[{"type":"text","text":"hi"},{"type":"image","url":"large image"}]},
			{"type":"agentMessage","text":"hello","other":"extra field"}]}`)
	var options session.PageOptions
	handler := NewHandler(stubSessions{
		history: func(id string, page session.PageOptions) (session.HistoryPage, error) {
			options = page
			return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{turn}, NextCursor: &cursor}, nil
		},
	}, "test-token")
	get := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/a/history"+query, nil)
		req.Header.Set("Authorization", "Bearer test-token")
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, req)
		return r
	}
	compact := get("?limit=3&view=messages")
	body := compact.Body.String()
	if compact.Code != 200 || strings.Contains(body, "large") || strings.Contains(body, "extra field") || strings.Contains(body, "commandExecution") {
		t.Fatalf("unexpected message view: %.500s", body)
	}
	for _, want := range []string{`"id":"t1"`, `"sessionId":"a"`, `"status":"interrupted"`, `"nextCursor":"next"`, `"completedAt":123`, `"requestId":"d1"`, `"clientId":"c1"`, `"text":"hi"`, `"text":"hello"`, `"message":"stopped"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s from %s", want, body)
		}
	}
	if options.IncludeModel || !options.OmitImages {
		t.Fatal("poll must be lightweight")
	}
	if r := get("?view=messages&model=1"); r.Code != 200 || !options.IncludeModel || !options.OmitImages {
		t.Error("initial compact history should preserve model lookup")
	}
	if r := get("?images=only"); r.Code != 200 || options.OmitImages || options.IncludeModel || !strings.Contains(r.Body.String(), "large image") || strings.Contains(r.Body.String(), "very large output") || strings.Contains(r.Body.String(), "hello") {
		t.Error("image page should exclude tools, replies and model lookup")
	}
	if full := get(""); !strings.Contains(full.Body.String(), "very large output") {
		t.Fatal("default history must still include native turn details")
	}
	if unknown := get("?view=other"); unknown.Code != 400 {
		t.Fatalf("invalid view status %d", unknown.Code)
	}
}
