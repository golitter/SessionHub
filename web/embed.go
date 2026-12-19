// Package web serves the same browser bundle for any SessionHub API handler.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

// A source-only checkout can still build and test the CLI. Vite writes
// static/dist before a release build, replacing the build instructions.
//
//go:embed static
var files embed.FS

// WithAPI keeps browser cookies and API requests on the same origin.
func WithAPI(api http.Handler) http.Handler {
	return withBundle(api, files)
}

func withBundle(api http.Handler, bundle fs.FS) http.Handler {
	index := "static/dist/index.html"
	if _, err := fs.Stat(bundle, index); err != nil {
		index = "static/unbuilt.html"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
			(path != "/" && !strings.HasPrefix(path, "/web/")) {
			api.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		name := index
		if path != "/" && path != "/web/" {
			asset := strings.TrimPrefix(path, "/web/")
			name = "static/dist/" + asset
			info, err := fs.Stat(bundle, name)
			if err != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
		}
		http.ServeFileFS(w, r, bundle, name)
	})
}
