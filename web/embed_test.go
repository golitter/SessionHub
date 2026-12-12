package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestBrowserAndAPIRoutes(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("api"))
	})
	assets := fstest.MapFS{
		"static/unbuilt.html":           {Data: []byte("build instructions")},
		"static/dist/index.html":        {Data: []byte("React entry")},
		"static/dist/assets/Chat-a1.js": {Data: []byte("lazy import")},
	}
	handler := withBundle(api, assets)
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/", 200, "React entry"},
		{"GET", "/web/", 200, "React entry"},
		{"HEAD", "/", 200, ""},
		{"GET", "/web/assets/Chat-a1.js", 200, "lazy import"},
		{"HEAD", "/web/assets/Chat-a1.js", 200, ""},
		{"GET", "/web/assets/", 404, ""},
		{"GET", "/web/unbuilt.html", 404, ""},
		{"GET", "/web/unknown", 404, ""},
		{"POST", "/", 202, "api"},
		{"POST", "/web/assets/Chat-a1.js", 202, "api"},
		{"GET", "/api/v1/projects", 202, "api"},
		{"POST", "/api/v1/browser-session", 202, "api"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || tc.status != 404 && w.Body.String() != tc.body {
			t.Errorf("%s %s: status %d, body %q", tc.method, tc.path, w.Code, w.Body)
		}
		if tc.status == 200 && (w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Cache-Control") != "no-store") {
			t.Errorf("missing browser response headers for %s", tc.path)
		}
	}
}

func TestAPIWorksBeforeBuildingWeb(t *testing.T) {
	handler := withBundle(http.NotFoundHandler(), fstest.MapFS{
		"static/unbuilt.html": {Data: []byte("build instructions")},
	})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusOK || w.Body.String() != "build instructions" {
		t.Fatalf("unexpected fallback: %d %q", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/sessions", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("API request did not reach the supplied handler: %d", w.Code)
	}
}
