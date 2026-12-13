package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"sync"
	"time"
)

const MailCodeLifetime = 10 * time.Minute
const mailSessionLifetime = time.Hour

// MailLogin holds either a reusable browser key digest or one temporary
// exchange and its grant. Persistent logins use independent browser cookies.
type MailLogin struct {
	persistent              bool
	mu                      sync.Mutex
	code, browser           [sha256.Size]byte
	codeUntil, sessionUntil time.Time
}

// NewPersistentMailLogin accepts only a separately configured web login key.
func NewPersistentMailLogin(key string) *MailLogin {
	if key == "" {
		return nil
	}
	return &MailLogin{persistent: true, code: sha256.Sum256([]byte("Bearer " + key))}
}

func (l *MailLogin) Persistent() bool {
	return l != nil && l.persistent
}

func (l *MailLogin) matchesBrowserKey(auth string) bool {
	if !l.Persistent() {
		return false
	}
	digest := sha256.Sum256([]byte(auth))
	return subtle.ConstantTimeCompare(digest[:], l.code[:]) == 1
}

func NewMailLogin() (*MailLogin, string, error) {
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", err
	}
	code := "SHM-" + base64.RawURLEncoding.EncodeToString(random[:])
	return &MailLogin{
		code:      sha256.Sum256([]byte("Bearer " + code)),
		codeUntil: time.Now().Add(MailCodeLifetime),
	}, code, nil
}

func (l *MailLogin) handle(w http.ResponseWriter, r *http.Request, auth string) {
	switch r.Method {
	case http.MethodPost:
		key, err := l.exchange(auth)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not issue a browser token")
		} else if key == "" {
			writeError(w, http.StatusUnauthorized, "invalid or expired login code")
		} else {
			writeJSON(w, http.StatusOK, map[string]string{"token": key})
		}
	case http.MethodDelete:
		if !l.valid(auth) {
			writeError(w, http.StatusUnauthorized, "a temporary browser token is required")
			return
		}
		l.Revoke()
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusUnauthorized, "a SessionHub bearer token is required")
	}
}

func (l *MailLogin) exchange(auth string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	digest := sha256.Sum256([]byte(auth))
	if !time.Now().Before(l.codeUntil) || subtle.ConstantTimeCompare(digest[:], l.code[:]) != 1 {
		return "", nil
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(random[:])
	l.codeUntil = time.Time{}
	l.browser = sha256.Sum256([]byte("Bearer " + key))
	l.sessionUntil = time.Now().Add(mailSessionLifetime)
	return key, nil
}

func (l *MailLogin) valid(auth string) bool {
	if l == nil || l.persistent {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	digest := sha256.Sum256([]byte(auth))
	return time.Now().Before(l.sessionUntil) && subtle.ConstantTimeCompare(digest[:], l.browser[:]) == 1
}

// Revoke invalidates an unused single-use code and any temporary grant
// issued before a delivery failure became known.
func (l *MailLogin) Revoke() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.codeUntil, l.sessionUntil = time.Time{}, time.Time{}
}
