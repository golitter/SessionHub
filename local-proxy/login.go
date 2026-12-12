// Package localproxy shares SessionHub's browser login with the central server.
package localproxy

import (
	"net/http"

	"sessionhub/local-proxy/internal/httpapi"
)

// WithBrowserLogin protects next with bearer and browser authentication.
// Each handler has independent browser sessions and no startup mail login.
func WithBrowserLogin(token string, next http.Handler) http.Handler {
	return httpapi.WithAuthentication(next, token, nil)
}
