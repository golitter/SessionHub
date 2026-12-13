package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	localproxy "sessionhub/local-proxy"
	"sessionhub/server/internal/registry"
)

type fakeRegistry []registry.Proxy

func (p fakeRegistry) List() []registry.Proxy { return p }

func (p fakeRegistry) Authorized(id, agent, auth string) bool {
	return id == "a" && agent == "codex" && auth == "Bearer machine"
}

var machines = fakeRegistry{
	{ID: "a", Name: "First", Agent: "codex"},
	{ID: "a", Name: "First", Agent: "dsh"},
	{ID: "b", Name: "Second", Agent: "codex"},
}

type link struct {
	offline string
	do      func(context.Context, string, string, string, string, []byte) (*http.Response, error)
}

func (l link) Online(id, agent string) bool { return l.offline != id+agent }

func (l link) Connect(w http.ResponseWriter, _ *http.Request, id, agent string) { w.WriteHeader(101) }

func (l link) Do(ctx context.Context, id, agent, method, path string, body []byte) (*http.Response, error) {
	return l.do(ctx, id, agent, method, path, body)
}

func result(status int, content string) (*http.Response, error) {
	h := make(http.Header)
	typ := "application/json"
	if strings.HasSuffix(content, "\n") {
		typ = "application/x-ndjson"
	}
	h.Set("Content-Type", typ)
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(content))}, nil
}

func call(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-SessionHub", "web")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestCredentialsAreNotInterchangeable(t *testing.T) {
	h := New("browser", machines, link{})
	for _, tt := range []struct {
		method, path, token string
		status              int
	}{
		{"GET", "sessions", "machine", 401}, {"GET", "connect/a/codex", "browser", 401},
		{"GET", "connect/b/codex", "machine", 401}, {"GET", "connect/a/codex", "machine", 101},
		{"POST", "browser-session", "machine", 401}, {"POST", "browser-session", "browser", 200},
	} {
		if w := call(h, tt.method, tt.path, "", tt.token); w.Code != tt.status {
			t.Errorf("%v: %d %v", tt, w.Code, w.Body.String())
		}
	}
}

func TestPersistentMailKeyIsOnlyForBrowserLogin(t *testing.T) {
	key := "SHK-" + strings.Repeat("a1", 32)
	h := NewWithMailLogin("browser", machines, link{}, localproxy.NewPersistentMailLogin(key))
	for _, tt := range []struct{ method, path string }{
		{"GET", "projects"}, {"GET", "connect/a/codex"}, {"POST", "mail-login"},
	} {
		if w := call(h, tt.method, tt.path, "", key); w.Code != 401 {
			t.Fatalf("unexpected access to %s: %d", tt.path, w.Code)
		}
	}
	if w := call(h, "POST", "browser-session", "", key+"x"); w.Code != 401 {
		t.Fatalf("incorrect login key accepted: %d", w.Code)
	}
	login := func() *http.Cookie {
		t.Helper()
		w := call(h, "POST", "browser-session", "", key)
		if w.Code != 200 || len(w.Result().Cookies()) != 1 || strings.Contains(w.Body.String(), key) {
			t.Fatal("browser login failed or disclosed its key")
		}
		return w.Result().Cookies()[0]
	}
	check := func(method string, cookie *http.Cookie, status int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/browser-session", nil)
		r.Header.Set("X-SessionHub", "web")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s browser session returned %d, want %d", method, w.Code, status)
		}
	}
	first, second := login(), login()
	check("DELETE", first, 204)
	check("GET", first, 204)
	check("GET", second, 200)
	check("GET", login(), 200)
	// Restart with the same key. A grant from the old process cannot be
	// restored, but the user can sign in again without waiting for email.
	h = NewWithMailLogin("browser", machines, link{}, localproxy.NewPersistentMailLogin(key))
	check("GET", second, 204)
	check("GET", login(), 200)
}

func TestCatalogPaginationAndIsolation(t *testing.T) {
	h := New("browser", machines, link{do: func(ctx context.Context, id, agent, method, path string, body []byte) (*http.Response, error) {
		u, _ := url.Parse(path)
		if u.Path == "/api/v1/projects" {
			return result(200, fmt.Sprintf(`{"projects":[{"id":"same","name":"demo","cwd":"/work","agent":%q}]}`, agent))
		}
		q := u.Query()
		if q.Get("cwd") != "/x+y" || q.Get("limit") != "1" {
			t.Errorf("query %s", path)
		}
		if q.Get("cursor") == "" {
			return result(200, fmt.Sprintf(`{"sessions":[{"id":"same","agent":%q,"updatedAt":2}],"nextCursor":%q}`, agent, id+agent))
		}
		if q.Get("cursor") != id+agent {
			t.Error("wrong cursor")
		}
		return result(200, fmt.Sprintf(`{"sessions":[{"id":"older","agent":%q,"updatedAt":1}],"nextCursor":null}`, agent))
	}})
	ids := map[string]bool{}
	for _, kind := range []string{"projects", "sessions"} {
		cursor := ""
		for n := 0; n < 8; n++ {
			w := call(h, "GET", kind+"?limit=1&cwd=%2Fx%2By&cursor="+url.QueryEscape(cursor), "", "browser")
			var v struct {
				Proxies            []struct{ Online bool }
				Projects, Sessions []map[string]any
				NextCursor         string
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Proxies) != 3 || !v.Proxies[0].Online || len(v.Sessions) > 1 {
				t.Fatal(w.Code, w.Body.String())
			}
			for _, s := range append(v.Projects, v.Sessions...) {
				id := s["id"].(string)
				if id == s["nativeId"] || ids[id] || s["proxyName"] == nil || s["proxyId"] == nil {
					t.Fatalf("bad route %v", s)
				}
				ids[id] = true
			}
			cursor = v.NextCursor
			if cursor == "" {
				break
			}
		}
	}
	if len(ids) != 9 {
		t.Fatalf("got %d resources", len(ids))
	}
	for _, q := range []string{"limit=0", "cursor=invalid", "limit=-1"} {
		if w := call(h, "GET", "sessions?"+q, "", "browser"); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}

func TestPartialCatalog(t *testing.T) {
	l := link{offline: "acodex", do: func(ctx context.Context, id, agent, method, path string, body []byte) (*http.Response, error) {
		if agent == "dsh" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if id != "b" {
			t.Error("dispatched to offline source")
		}
		return result(200, `{"sessions":[{"id":"ok","agent":"codex"}]}`)
	}}
	g := gateway{registry: machines, hub: l, listTimeout: 50 * time.Millisecond}
	w := httptest.NewRecorder()
	g.sessions(w, httptest.NewRequest("GET", "/api/v1/sessions", nil))
	var v struct {
		Proxies []struct {
			Online bool
			Error  string
		}
		Sessions []struct{ NativeID string }
	}
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Proxies) != 3 || v.Proxies[0].Online || v.Proxies[1].Error == "" || len(v.Sessions) != 1 || v.Sessions[0].NativeID != "ok" {
		t.Fatal(w.Body.String())
	}
}

func TestPartialPageRetriesFailedPositionOnce(t *testing.T) {
	for _, recover := range []bool{true, false} {
		h := New("browser", machines[:2], link{do: func(ctx context.Context, id, agent, method, path string, body []byte) (*http.Response, error) {
			u, _ := url.Parse(path)
			q := u.Query()
			switch q.Get("cursor") {
			case "":
				return result(200, fmt.Sprintf(`{"sessions":[{"id":"one","agent":%q}],"nextCursor":"two"}`, agent))
			case "two":
				if agent == "dsh" || recover && q.Get("limit") == "2" {
					return result(200, fmt.Sprintf(`{"sessions":[{"id":"two","agent":%q}]}`, agent))
				}
				return nil, io.ErrUnexpectedEOF
			}
			t.Errorf("bad cursor %s", path)
			return nil, io.ErrUnexpectedEOF
		}})
		cursor := ""
		for i := 0; i < 3; i++ {
			w := call(h, "GET", "sessions?limit=2&cursor="+cursor, "", "browser")
			var data catalog
			if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if i < 2 {
				if data.Next == nil || *data.Next == cursor {
					t.Fatalf("lost pagination at page %d: %s", i+1, w.Body.String())
				}
				cursor = *data.Next
			}
			if i == 1 && (len(data.Sessions) != 1 || data.Proxies[0].Error == "") {
				t.Fatal(w.Body.String())
			}
			if i == 2 && (data.Next != nil || recover != (len(data.Sessions) == 1)) {
				t.Fatal(w.Body.String())
			}
		}
	}
}

func TestPublicLoginIdentifiesServerWithoutRevealingRegistry(t *testing.T) {
	w := call(New("browser", machines, link{}), "GET", "browser-session", "", "")
	if w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("X-SessionHub-Mode") != "unified" {
		t.Fatalf("missing server mode on the login page: %d %v", w.Code, w.Header())
	}
}

func TestCreationRoutesAreScopedToMachineAndAgent(t *testing.T) {
	h := New("browser", machines, link{do: func(ctx context.Context, id, agent, method, path string, body []byte) (*http.Response, error) {
		if method == "GET" && path == "/api/v1/projects" {
			return result(200, fmt.Sprintf(`{"projects":[],"assistants":[{"id":"independent","name":%q,"cwd":"","agent":%q,"independent":true}]}`, agent, agent))
		}
		if method == "GET" && strings.HasPrefix(path, "/api/v1/sessions?") {
			return result(200, fmt.Sprintf(`{"sessions":[{"id":"one","agent":%q,"cwd":"/same","historyProjectId":"history-same"},{"id":"two","agent":%q,"independent":true,"cwd":"/home/demo/.sessionhub/%s/20261213-000000000000000000000000"}]}`, agent, agent, agent))
		}
		if method != "POST" || string(body) != `{"text":"hello"}` {
			t.Errorf("unexpected %s %s body %s", method, path, body)
		}
		switch path {
		case "/api/v1/projects/independent/sessions":
			return result(200, fmt.Sprintf(`{"type":"session.created","sessionId":"fresh","independent":true,"cwd":"/temp/%s/%s"}
`, id, agent))
		case "/api/v1/projects/history-same/sessions":
			return result(200, fmt.Sprintf(`{"type":"session.created","sessionId":"%s-%s","cwd":"/same"}
`, id, agent))
		}
		t.Errorf("unexpected path %s", path)
		return nil, io.ErrUnexpectedEOF
	}})
	read := func(path, key string) []object {
		w := call(h, "GET", path, "", "browser")
		var data map[string]json.RawMessage
		var rows []object
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || json.Unmarshal(data[key], &rows) != nil {
			t.Fatalf("%s: %s", key, w.Body.String())
		}
		return rows
	}
	assistants := read("projects", "assistants")
	sessions := read("sessions", "sessions")
	if len(assistants) != 3 || len(sessions) != 6 {
		t.Fatalf("got %d assistants, %d sessions", len(assistants), len(sessions))
	}
	for i, p := range machines {
		a, history, standalone := assistants[i], sessions[2*i], sessions[2*i+1]
		if a.text("nativeId") != "independent" || a.text("proxyId") != p.ID || string(a["independent"]) != "true" ||
			string(standalone["independent"]) != "true" || standalone.text("historyProjectId") != "" {
			t.Fatal("wrong creation metadata")
		}
		for target, native := range map[string]string{a.text("id"): "independent", history.text("historyProjectId"): "history-same"} {
			if target != qualified(p, "projects", native) {
				t.Fatalf("bad route %q", target)
			}
			w := call(h, "POST", "projects/"+target+"/sessions", `{"text":"hello"}`, "browser")
			var event object
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &event) != nil || event.text("proxyId") != p.ID {
				t.Fatalf("creation: %s", w.Body.String())
			}
			sid := p.ID + "-" + p.Agent
			if native == "independent" {
				sid = "fresh"
				if event.text("cwd") != "/temp/"+p.ID+"/"+p.Agent || string(event["independent"]) != "true" {
					t.Fatal(w.Body.String())
				}
			}
			if event.text("sessionId") != qualified(p, "sessions", sid) {
				t.Fatal("new session changed source")
			}
		}
	}
}

func TestNoAssistantFallbackForOfflineMachines(t *testing.T) {
	h := New("browser", machines[:1], link{offline: "acodex"})
	w := call(h, "GET", "projects", "", "browser")
	if !strings.Contains(w.Body.String(), `"assistants":[]`) {
		t.Fatalf("expected an empty assistant picker, got %s", w.Body.String())
	}
}
