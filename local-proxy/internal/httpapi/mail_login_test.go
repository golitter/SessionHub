package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func mailAuthRequest(h http.Handler, method, path, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const loginEndpoint = "/api/v1/mail-login"

func TestMailLoginIsSingleUseAndNeverReturnsTheProxyToken(t *testing.T) {
	login, code, err := NewMailLogin()
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithMailLogin(stubSessions{list: func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{}, nil
	}}, "private-proxy-token", login)
	if !strings.HasPrefix(code, "SHM-") || len(code) < 26 {
		t.Fatal("missing high-entropy startup code")
	}
	for _, req := range []struct{ method, path, key string }{
		{"GET", "/api/v1/sessions", code},
		{"GET", loginEndpoint, code},
		{"POST", loginEndpoint, "wrong-code"},
		{"POST", loginEndpoint, ""},
	} {
		if got := mailAuthRequest(h, req.method, req.path, req.key); got.Code != 401 {
			t.Fatalf("unexpected authorization for %s %s: %d", req.method, req.path, got.Code)
		}
	}
	// A phone and a second tab can submit the same code at the same time.
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- mailAuthRequest(h, "POST", loginEndpoint, code) }()
	}
	ok, used := <-results, <-results
	if ok.Code != http.StatusOK {
		ok, used = used, ok
	}
	var result struct{ Token string }
	if ok.Code != 200 || used.Code != 401 || ok.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(ok.Body.Bytes(), &result) != nil || result.Token == "" || result.Token == code ||
		strings.Contains(ok.Body.String(), "private-proxy-token") || strings.Contains(used.Body.String(), code) {
		t.Fatal("expected one independent, uncached browser credential")
	}
	for _, key := range []string{"private-proxy-token", result.Token} {
		if got := mailAuthRequest(h, "GET", "/api/v1/sessions", key); got.Code != 200 {
			t.Fatalf("valid token refused with HTTP %d", got.Code)
		}
	}
	login.sessionUntil = time.Now().Add(-time.Second)
	if mailAuthRequest(h, "GET", "/api/v1/sessions", result.Token).Code != 401 ||
		mailAuthRequest(h, "GET", "/api/v1/sessions", "private-proxy-token").Code != 200 {
		t.Fatal("temporary login expiry must not affect the local token")
	}
}

func TestExpiredOrDisabledMailLogin(t *testing.T) {
	login, code, err := NewMailLogin()
	if err != nil {
		t.Fatal(err)
	}
	login.codeUntil = time.Now().Add(-time.Second)
	for _, h := range []http.Handler{
		NewHandlerWithMailLogin(stubSessions{}, "local-token", login),
		NewHandler(stubSessions{}, "local-token"),
	} {
		if got := mailAuthRequest(h, "POST", loginEndpoint, code); got.Code != 401 {
			t.Fatalf("expired or disabled code returned %d", got.Code)
		}
	}
}

func TestDisconnectEndsOnlyTheTemporaryMailLogin(t *testing.T) {
	login, code, err := NewMailLogin()
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithMailLogin(stubSessions{list: func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{}, nil
	}}, "local-token", login)
	exchange := mailAuthRequest(h, "POST", loginEndpoint, code)
	var result struct{ Token string }
	if exchange.Code != 200 || json.Unmarshal(exchange.Body.Bytes(), &result) != nil || result.Token == "" {
		t.Fatal("expected an active temporary login")
	}
	if mailAuthRequest(h, "DELETE", loginEndpoint, code).Code != 401 ||
		mailAuthRequest(h, "GET", "/api/v1/sessions", result.Token).Code != 200 {
		t.Fatal("disconnect requires the temporary login")
	}
	if rec := mailAuthRequest(h, "DELETE", loginEndpoint, result.Token); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("disconnect returned HTTP %d", rec.Code)
	}
	if mailAuthRequest(h, "GET", "/api/v1/sessions", result.Token).Code != 401 ||
		mailAuthRequest(h, "POST", loginEndpoint, code).Code != 401 ||
		mailAuthRequest(h, "GET", "/api/v1/sessions", "local-token").Code != 200 {
		t.Fatal("disconnect should retire the temporary login without reactivating its code or affecting the main token")
	}
}
