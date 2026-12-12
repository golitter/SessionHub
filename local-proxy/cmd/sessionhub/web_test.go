package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/web"
)

func TestWebPageLoadsWithoutExposingSessions(t *testing.T) {
	const token = "test-private-proxy-token"
	handler := web.WithAPI(httpapi.NewHandler(nil, token))
	load := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 || strings.Contains(rec.Body.String(), token) {
			t.Fatalf("unexpected public response for %s (HTTP %d)", path, rec.Code)
		}
		return rec
	}
	page := load("/")
	if !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("not an HTML page: %v", page.Header())
	}
	// Fetch the entry points the browser will use from the embedded page.
	refs := regexp.MustCompile(`(?:src|href)="(/[^"]+)"`).FindAllStringSubmatch(page.Body.String(), -1)
	for _, ref := range refs {
		load(ref[1])
	}
	for _, path := range []string{"/api/v1/sessions", "/api/v1/sessions/a/history", "/api/v1/sessions/a/messages", "/api/v1/sessions/a/queue"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/queue") {
			method = http.MethodPost
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated %s returned HTTP %d", path, rec.Code)
		}
	}
}
