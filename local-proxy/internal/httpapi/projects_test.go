package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

type startStub struct {
	stubSessions
	start func(string, string, func(session.Event) error) error
}

func (s startStub) StartSession(_ context.Context, cwd, text string, emit func(session.Event) error) error {
	return s.start(cwd, text, emit)
}

func projectRequest(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer test-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request)
	return w
}

func TestProjectsDefaultEmptyAndPrivate(t *testing.T) {
	h := NewHandler(testBrowserAdapter(), "test-token")
	if webRequest(h, "GET", "/api/v1/projects", "", nil).Code != 401 {
		t.Fatal("list should require login")
	}
	w := projectRequest(h, "GET", "projects", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"projects":[]}` {
		t.Fatalf("expected empty projects by default, got %d %s", w.Code, w.Body.String())
	}
	if w := projectRequest(h, "POST", "projects/sample/sessions", `{"text":"start"}`); w.Code != 404 {
		t.Fatalf("unconfigured session must not be a project, got %d", w.Code)
	}
}

func TestStartOnlyInConfiguredProjects(t *testing.T) {
	root := t.TempDir()
	one, two := filepath.Join(root, "中文 项目"), t.TempDir()
	if err := os.Mkdir(one, 0700); err != nil {
		t.Fatal(err)
	}
	projects, err := ConfigureProjects("codex", []string{one, two})
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	calls := 0
	adapter := startStub{start: func(cwd, text string, emit func(session.Event) error) error {
		calls++
		if cwd != projects[0].Cwd || text != "第一条" {
			t.Fatalf("wrong destination or message %q %q", cwd, text)
		}
		if err := emit(session.Event{Type: "session.created", SessionID: "new-id", Cwd: cwd}); err != nil {
			return err
		}
		w := projectRequest(h, "POST", "sessions/new-id/messages", `{"text":"again"}`)
		if w.Code != 409 {
			t.Fatalf("first turn must hold the write lock, got %d", w.Code)
		}
		return errors.New("turn start failed")
	}}
	h = NewHandlerWithMailLogin(adapter, "test-token", nil, projects...)
	list := projectRequest(h, "GET", "projects", "")
	var result struct {
		Projects []Project `json:"projects"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &result); err != nil || len(result.Projects) != 2 {
		t.Fatalf("list returned %s: %v", list.Body.String(), err)
	}
	p := result.Projects[0]
	if p.Name != "中文 项目" || p.Agent != "codex" || p.Cwd != projects[0].Cwd || p.ID == "" || p.ID == result.Projects[1].ID || strings.ContainsAny(p.ID, `/\\`) {
		t.Fatalf("unexpected project: %+v", p)
	}
	path := "projects/" + p.ID + "/sessions"
	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"projects/unknown/sessions", `{"text":"no"}`, 404},
		{path, `{"text":" "}`, 400},
		{path, `{"cwd":"/tmp","text":"no"}`, 400},
		{path, `{"text":"no","requestId":"unsupported"}`, 400},
		{path + "?cwd=other", `{"text":"no"}`, 400},
	} {
		if w := projectRequest(h, "POST", tc.path, tc.body); w.Code != tc.code {
			t.Errorf("request %s %s returned %d", tc.path, tc.body, w.Code)
		}
	}
	w := projectRequest(h, "POST", path, `{"text":"第一条"}`)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" || strings.Count(w.Body.String(), `"sessionId":"new-id"`) != 2 || !strings.Contains(w.Body.String(), `"type":"turn.error"`) {
		t.Errorf("expected a streamed error for the new ID, got %d %s", w.Code, w.Body.String())
	}
	if err := os.Rename(one, one+".renamed"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(one, 0700); err != nil {
		t.Fatal(err)
	}
	if w := projectRequest(h, "POST", path, `{"text":"changed"}`); w.Code != 409 || calls != 1 {
		t.Fatalf("a replaced project must not start a session, got %d, %d calls", w.Code, calls)
	}
}
