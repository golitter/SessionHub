package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The API handler is reusable without shipping a browser client. Only the
// executable that combines both handlers should answer public page requests.
func TestAPIAloneDoesNotServePublicPages(t *testing.T) {
	handler := NewHandler(stubSessions{}, "test-private-proxy-token")
	for _, path := range []string{"/", "/web/app.js"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unwrapped API responded to %s with HTTP %d", path, rec.Code)
		}
	}
}
