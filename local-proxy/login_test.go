package localproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBrowserLoginProtectsServerRoutes(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	handler := WithBrowserLogin("server-test", next)
	req := httptest.NewRequest("POST", "/api/v1/browser-session", nil)
	req.Header.Set("X-SessionHub", "web")
	req.Header.Set("Authorization", "Bearer server-test")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if rec.Code != 200 || len(cookies) != 1 {
		t.Fatalf("browser login returned %d and %d cookies", rec.Code, len(cookies))
	}
	req = httptest.NewRequest("GET", "/api/v1/proxies", nil)
	req.Header.Set("X-SessionHub", "web")
	check := func(h http.Handler, want int) {
		t.Helper()
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
	}
	check(handler, http.StatusUnauthorized)
	req.AddCookie(cookies[0])
	check(handler, http.StatusAccepted)
	check(WithBrowserLogin("another-server", next), http.StatusUnauthorized)
}
