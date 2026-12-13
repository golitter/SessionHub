// Package localproxy shares SessionHub's browser login with the central server.
package localproxy

import (
	"net/http"

	"sessionhub/local-proxy/internal/httpapi"
)

// MailLogin holds the configured startup email login.
type MailLogin = httpapi.MailLogin

// NewMailLogin creates a login for one server lifetime.
func NewMailLogin() (*MailLogin, string, error) {
	return httpapi.NewMailLogin()
}

// NewPersistentMailLogin enables repeat browser logins without granting
// direct Bearer access to business APIs or proxy connections.
func NewPersistentMailLogin(key string) *MailLogin {
	return httpapi.NewPersistentMailLogin(key)
}

// WithBrowserLogin protects next with bearer and browser authentication.
func WithBrowserLogin(token string, next http.Handler) http.Handler {
	return WithMailLogin(token, next, nil)
}

// WithMailLogin accepts an optional email credential in the same login flow.
func WithMailLogin(token string, next http.Handler, login *MailLogin) http.Handler {
	return httpapi.WithAuthentication(next, token, login)
}
