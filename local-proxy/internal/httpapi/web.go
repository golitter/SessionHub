package httpapi

import (
	"embed"
	"net/http"
	"strings"
)

// Only these static files are public. The browser uses the existing bearer
// token API for all session data, including the first list request.
//
//go:embed web/index.html web/*.js web/app.css web/logo.svg
var web embed.FS

func serveWeb(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	path := r.URL.Path
	if path == "/" {
		path = "/web/index.html"
	}
	if !strings.HasPrefix(path, "/web/") {
		return false
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFileFS(w, r, web, path[1:])
	return true
}
