package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const browserLifetime = 7 * 24 * time.Hour

// A browser gets a revocable credential instead of storing the proxy token.
// Keep mail grants in MailLogin so a late delivery failure revokes them too.
type browserSessions struct {
	mail   *MailLogin
	mu     sync.Mutex
	grants map[[sha256.Size]byte]time.Time
}

func newBrowserSessions(mail *MailLogin) *browserSessions {
	return &browserSessions{mail: mail, grants: make(map[[sha256.Size]byte]time.Time)}
}

func browserRequest(r *http.Request) bool {
	// SameSite alone does not distinguish two applications on different ports.
	if r.Header.Get("X-SessionHub") != "web" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origin := r.Header.Get("Origin")
	return origin == "" || strings.EqualFold(origin, scheme+r.Host)
}

func browserCookie(r *http.Request) *http.Cookie {
	name := "sessionhub"
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		name += "_" + port
	}
	return &http.Cookie{Name: name, Path: "/api/v1/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode}
}

func (b *browserSessions) valid(r *http.Request) bool {
	if !browserRequest(r) {
		return false
	}
	cookie, err := r.Cookie(browserCookie(r).Name)
	if err != nil {
		return false
	}
	if b.mail.valid("Bearer " + cookie.Value) {
		return true
	}
	digest := sha256.Sum256([]byte(cookie.Value))
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Now().Before(b.grants[digest]) {
		return true
	}
	delete(b.grants, digest)
	return false
}

func (b *browserSessions) forget(r *http.Request) {
	c, err := r.Cookie(browserCookie(r).Name)
	if err != nil {
		return
	}
	if b.mail.valid("Bearer " + c.Value) {
		b.mail.Revoke()
		return
	}
	b.mu.Lock()
	delete(b.grants, sha256.Sum256([]byte(c.Value)))
	b.mu.Unlock()
}

func (b *browserSessions) issue() (string, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	value := base64.RawURLEncoding.EncodeToString(key[:])
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for digest, expiry := range b.grants {
		if !now.Before(expiry) {
			delete(b.grants, digest)
		}
	}
	b.grants[sha256.Sum256([]byte(value))] = now.Add(browserLifetime)
	return value, nil
}

func (b *browserSessions) handle(w http.ResponseWriter, r *http.Request, master bool) {
	if !browserRequest(r) {
		writeError(w, 403, "a same-origin SessionHub request is required")
		return
	}
	c := browserCookie(r)
	switch r.Method {
	case http.MethodGet:
		if !b.valid(r) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case http.MethodPost:
		var err error
		if master || b.mail.matchesBrowserKey(r.Header.Get("Authorization")) {
			c.Value, err = b.issue()
			c.MaxAge = int(browserLifetime / time.Second)
		} else if b.mail != nil && !b.mail.Persistent() {
			c.Value, err = b.mail.exchange(r.Header.Get("Authorization"))
			c.MaxAge = int(mailSessionLifetime / time.Second)
		}
		if err != nil {
			writeError(w, 500, "could not create a browser login")
			return
		}
		if c.Value == "" {
			writeError(w, 401, "invalid token or expired login code")
			return
		}
		b.forget(r)
		http.SetCookie(w, c)
	case http.MethodDelete:
		b.forget(r)
		c.MaxAge = -1
		http.SetCookie(w, c)
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeError(w, 405, "unsupported browser login operation")
		return
	}
	writeJSON(w, 200, map[string]bool{"connected": true})
}
