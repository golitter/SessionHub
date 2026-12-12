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
