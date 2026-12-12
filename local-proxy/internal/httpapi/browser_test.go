package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const browserPath = "/api/v1/browser-session"

func webRequest(h http.Handler, method, path, key string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("X-SessionHub", "web")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func testBrowserAdapter() stubSessions {
	return stubSessions{list: func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{Sessions: []session.Session{{ID: "sample"}}}, nil
	}}
}

func signIn(t *testing.T, h http.Handler, key string) *http.Cookie {
	t.Helper()
	return signInAt(t, h, key, "")
}

func signInAt(t *testing.T, h http.Handler, key, origin string) *http.Cookie {
	t.Helper()
	res := webRequest(h, "POST", origin+browserPath, key, nil)
	if res.Code != 200 || len(res.Result().Cookies()) != 1 || strings.Contains(res.Body.String(), key) {
		t.Fatalf("expected a private browser login, got HTTP %d", res.Code)
	}
	c := res.Result().Cookies()[0]
	if c.Value == "" || c.Value == key || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/api/v1/" || c.Domain != "" || c.MaxAge <= 0 {
		t.Fatal("browser login should be independent, limited and persistent")
	}
	return c
}

func TestRememberBrowserAndDisconnectOneDevice(t *testing.T) {
	h := NewHandler(testBrowserAdapter(), "test-private-master")
	for _, key := range []string{"", "invalid"} {
		r := webRequest(h, "POST", browserPath, key, nil)
		if r.Code != 401 || len(r.Result().Cookies()) != 0 {
			t.Fatalf("unexpected login with invalid key: %d", r.Code)
		}
	}
	c := signIn(t, h, "test-private-master")
	other := signIn(t, h, "test-private-master")
	if c.MaxAge != 7*24*60*60 || c.Value == other.Value {
		t.Fatal("expected independent week-long browser logins")
	}
	const list = "/api/v1/sessions"
	for _, path := range []string{browserPath, list} {
		if res := webRequest(h, "GET", path, "", c); res.Code != 200 {
			t.Fatalf("restore %s: %d", path, res.Code)
		}
	}
	if res := webRequest(h, "GET", list, "wrong", c); res.Code != 401 {
		t.Fatal("an explicit incorrect bearer must not use ambient login")
	}
	logout := webRequest(h, "DELETE", browserPath, "", c)
	if logout.Code != 204 || len(logout.Result().Cookies()) != 1 || logout.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("logout did not clear the browser cookie")
	}
	if webRequest(h, "GET", list, "", c).Code != 401 || webRequest(h, "GET", list, "", other).Code != 200 ||
		webRequest(h, "GET", list, "test-private-master", nil).Code != 200 {
		t.Fatal("logout must revoke just one browser")
	}
	if webRequest(NewHandler(testBrowserAdapter(), "test-private-master"), "GET", list, "", other).Code != 401 {
		t.Fatal("browser login survived proxy restart")
	}
}

func TestExpiredGrantIsDiscardedWithoutRefresh(t *testing.T) {
	browsers := newBrowserSessions(nil)
	value, err := browsers.issue()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", browserPath, nil)
	req.Header.Set("X-SessionHub", "web")
	c := browserCookie(req)
	c.Value = value
	req.AddCookie(c)
	for digest, until := range browsers.grants {
		if !browsers.valid(req) || browsers.grants[digest] != until {
			t.Fatal("a read should keep the original fixed expiry")
		}
		browsers.grants[digest] = time.Now().Add(-time.Second)
	}
	if browsers.valid(req) || len(browsers.grants) != 0 {
		t.Fatal("expired grant was kept")
	}
}

func TestDifferentProxyPortsKeepIndependentBrowserLogins(t *testing.T) {
	codex := NewHandler(testBrowserAdapter(), "codex-private")
	dsh := NewHandler(testBrowserAdapter(), "dsh-private")
	a := signInAt(t, codex, "codex-private", "http://127.0.0.1:3210")
	b := signInAt(t, dsh, "dsh-private", "http://127.0.0.1:3211")
	if a.Name == b.Name {
		t.Fatal("one proxy would overwrite the other's cookie")
	}
	for host, h := range map[string]http.Handler{"127.0.0.1:3210": codex, "127.0.0.1:3211": dsh} {
		req := httptest.NewRequest("GET", "http://"+host+"/api/v1/sessions", nil)
		req.Header.Set("X-SessionHub", "web")
		req.AddCookie(a)
		req.AddCookie(b)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != 200 {
			t.Errorf("expected %s to select its login, got %d", host, res.Code)
		}
	}
}

func TestBrowserLoginRequiresSameOriginRequests(t *testing.T) {
	h := NewHandler(testBrowserAdapter(), "private-token")
	cookie := signIn(t, h, "private-token")
	for _, tc := range []struct{ header, origin, site string }{
		{"", "", ""}, {"web", "http://another.test", ""}, {"web", "http://example.com:3212", "same-site"}, {"web", "null", ""}, {"web", "", "cross-site"},
	} {
		req := httptest.NewRequest("GET", "/api/v1/sessions", nil)
		req.AddCookie(cookie)
		req.Header.Set("X-SessionHub", tc.header)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Sec-Fetch-Site", tc.site)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != 401 && res.Code != 403 {
			t.Errorf("unexpected cookie use for %+v: %d", tc, res.Code)
		}
	}
}

func TestBrowserMailLoginKeepsOneHourLimit(t *testing.T) {
	for _, action := range []string{"expire", "revoke", "logout"} {
		t.Run(action, func(t *testing.T) {
			login, code, err := NewMailLogin()
			if err != nil {
				t.Fatal(err)
			}
			h := NewHandlerWithMailLogin(testBrowserAdapter(), "private-token", login)
			c := signIn(t, h, code)
			if c.MaxAge != 3600 || webRequest(h, "POST", browserPath, code, nil).Code != 401 ||
				webRequest(h, "GET", "/api/v1/sessions", "", c).Code != 200 {
				t.Fatal("mail login must stay single-use and work after reload")
			}
			switch action {
			case "expire":
				login.sessionUntil = time.Now().Add(-time.Second)
			case "revoke":
				login.Revoke()
			case "logout":
				webRequest(h, "DELETE", browserPath, "", c)
			}
			if webRequest(h, "GET", "/api/v1/sessions", "", c).Code != 401 {
				t.Fatal("mail login outlived its grant")
			}
		})
	}
}
