package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

type workspaceStub struct {
	startStub
	agent string
}

func (s workspaceStub) Agent() string { return s.agent }

func workspaceHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

type listedSession struct {
	ID, Cwd, HistoryProjectID string
	Independent               bool
}

func listWorkspaces(t *testing.T, h http.Handler, query string) []listedSession {
	t.Helper()
	w := projectRequest(h, "GET", "sessions"+query, "")
	var result struct{ Sessions []listedSession }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Sessions) == 0 {
		t.Fatalf("list returned %d %s", w.Code, w.Body.String())
	}
	return result.Sessions
}

const independentPath = "projects/independent/sessions"

func TestWorkspaceDirectoriesWithTrailingSeparators(t *testing.T) {
	home := workspaceHome(t)
	dir := filepath.Join(home, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	suffix := strings.Repeat(string(filepath.Separator), 2)
	for _, agent := range []string{"codex", "dsh"} {
		t.Run(agent, func(t *testing.T) {
			managed := filepath.Join(home, ".sessionhub", agent, "20261213-12345678901234567890abcd")
			items := []session.Session{
				{ID: "old", Agent: agent, Cwd: dir + suffix},
				{ID: "independent", Agent: agent, Cwd: managed + suffix},
			}
			if agent == "dsh" {
				items[1].OriginalCwd, items[1].Cwd = items[1].Cwd, dir
			}
			adapter := workspaceStub{agent: agent}
			adapter.list = func(string, session.PageOptions) (session.SessionPage, error) {
				return session.SessionPage{Sessions: items}, nil
			}
			adapter.start = func(cwd, _ string, emit func(session.Event) error) error {
				if cwd != dir {
					t.Fatalf("wrong project %q", cwd)
				}
				if err := emit(session.Event{Type: "session.created", Cwd: cwd, SessionID: "new"}); err != nil {
					return err
				}
				return emit(session.Event{Type: "turn.accepted", Cwd: dir + suffix, SessionID: "new"})
			}
			h := NewHandler(adapter, "test-token")
			rows := listWorkspaces(t, h, "")
			if rows[0].Cwd != dir || rows[0].HistoryProjectID == "" || !rows[1].Independent || rows[1].HistoryProjectID != "" {
				t.Fatalf("directory classification: %+v", rows)
			}
			path := "projects/" + rows[0].HistoryProjectID + "/sessions"
			w := projectRequest(h, "POST", path, `{"text":"hello"}`)
			dec := json.NewDecoder(w.Body)
			for _, kind := range []string{"session.created", "turn.accepted"} {
				var event session.Event
				if w.Code != 200 || dec.Decode(&event) != nil || event.Type != kind || event.Cwd != rows[0].Cwd {
					t.Fatalf("%s did not confirm the listed directory: %d %+v", kind, w.Code, event)
				}
			}
			items = items[1:]
			if w := projectRequest(h, "POST", path, `{"text":"hello"}`); w.Code != 404 {
				t.Fatalf("independent row used for historical creation: %d", w.Code)
			}
		})
	}
}

func TestConfiguredProjectListTracksDirectoryAvailability(t *testing.T) {
	home := workspaceHome(t)
	dir := filepath.Join(home, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	projects, err := ConfigureProjects("codex", []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	adapter := workspaceStub{agent: "codex"}
	adapter.list = func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{Sessions: []session.Session{{ID: "old", Agent: "codex", Cwd: dir}}}, nil
	}
	h := NewHandlerWithMailLogin(adapter, "test-token", nil, projects...)
	check := func(count int) {
		t.Helper()
		w := projectRequest(h, "GET", "projects", "")
		var data struct{ Projects, Assistants []Project }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Projects == nil || len(data.Projects) != count || len(data.Assistants) != 1 {
			t.Fatalf("wanted %d available projects and one assistant, got %s", count, w.Body.String())
		}
		if count == 1 && data.Projects[0].ID != projects[0].ID {
			t.Fatalf("restored project changed identity: %+v", data.Projects)
		}
	}
	moved := dir + ".moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if listWorkspaces(t, h, "")[0].HistoryProjectID != "" {
		t.Fatal("replacement directory advertised via history")
	}
	check(0)
	if err := os.Rename(dir, dir+".replacement"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	check(1)
	if listWorkspaces(t, h, "")[0].HistoryProjectID == "" {
		t.Fatal("original directory unavailable after restoration")
	}
}

func TestIndependentSessionDirectories(t *testing.T) {
	for agent, name := range map[string]string{"codex": "Codex", "dsh": "DSH"} {
		t.Run(agent, func(t *testing.T) {
			home := workspaceHome(t)
			root := filepath.Join(home, ".sessionhub")
			adapter := workspaceStub{agent: agent}
			var items []session.Session
			adapter.list = func(string, session.PageOptions) (session.SessionPage, error) {
				return session.SessionPage{Sessions: items}, nil
			}
			adapter.start = func(cwd, text string, emit func(session.Event) error) error {
				if text != "hello" || filepath.Dir(cwd) != filepath.Join(root, agent) || !regexp.MustCompile(`^[0-9]{8}-[0-9a-f]{24}$`).MatchString(filepath.Base(cwd)) {
					t.Fatalf("unexpected independent session in %q with %q", cwd, text)
				}
				for _, path := range []string{root, filepath.Dir(cwd), cwd} {
					info, err := os.Lstat(path)
					if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0700) {
						t.Fatalf("expected private directory %q: %v %v", path, info, err)
					}
				}
				id := filepath.Base(cwd)
				entry := session.Session{ID: id, Agent: agent, Cwd: cwd}
				if agent == "dsh" {
					entry.OriginalCwd, entry.Cwd = cwd, home
				}
				items = append(items, entry)
				return emit(session.Event{Type: "session.created", SessionID: id, Cwd: cwd})
			}
			h := NewHandler(adapter, "test-token")
			w := projectRequest(h, "GET", "projects", "")
			var targets struct {
				Projects   []Project
				Assistants []struct {
					ID, Name, Agent, Cwd string
					Independent          bool
				}
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &targets) != nil || targets.Projects == nil || len(targets.Projects) != 0 || len(targets.Assistants) != 1 {
				t.Fatalf("expected one assistant, got %s", w.Body.String())
			}
			if a := targets.Assistants[0]; a.ID != "independent" || a.Name != name || a.Agent != agent || a.Cwd != "" || !a.Independent {
				t.Fatalf("unexpected assistant: %+v", a)
			}
			for _, body := range []string{`{"text":" "}`, `{"text":"hello","cwd":"/tmp"}`, `{"text":"hello","requestId":"bad"}`} {
				if w := projectRequest(h, "POST", independentPath, body); w.Code != 400 {
					t.Fatalf("%s returned %d", body, w.Code)
				}
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("listing or invalid input created a directory")
			}
			for i := 0; i < 2; i++ {
				w := projectRequest(h, "POST", independentPath, `{"text":"hello"}`)
				var event struct {
					Type, Cwd   string
					Independent bool
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &event) != nil || event.Type != "session.created" || !event.Independent || len(items) != i+1 || filepath.Base(event.Cwd) != items[i].ID {
					t.Fatalf("create returned %d %s", w.Code, w.Body.String())
				}
			}
			if items[0].ID == items[1].ID {
				t.Fatal("reused directory")
			}
			// Discovery must also work after restarting the proxy.
			rows := listWorkspaces(t, NewHandler(adapter, "test-token"), "")
			for _, row := range rows {
				if !row.Independent || row.HistoryProjectID != "" {
					t.Fatalf("unexpected history: %+v", row)
				}
			}
		})
	}
}

func TestIndependentRejectsRedirectedParents(t *testing.T) {
	for _, part := range []string{".sessionhub", "codex"} {
		t.Run(part, func(t *testing.T) {
			home := workspaceHome(t)
			parent := home
			if part == "codex" {
				parent = filepath.Join(home, ".sessionhub")
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
			}
			target := t.TempDir()
			if err := os.Symlink(target, filepath.Join(parent, part)); err != nil {
				t.Skip(err)
			}
			if _, err := ConfigureProjects("codex", []string{filepath.Join(parent, part)}); err == nil {
				t.Fatal("configured a path inside the managed tree")
			}
			h := NewHandler(workspaceStub{agent: "codex"}, "test-token")
			if w := projectRequest(h, "POST", independentPath, `{"text":"hello"}`); w.Code != 409 {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("redirected: %v %v", entries, err)
			}
		})
	}
}

func TestHistoryProjectRecheckedOnStart(t *testing.T) {
	home := workspaceHome(t)
	dir := filepath.Join(home, "repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	item := session.Session{Agent: "codex", ID: "old", Cwd: dir}
	adapter := workspaceStub{agent: "codex"}
	visible, cycle := true, false
	var listErr error
	next := "more"
	adapter.list = func(cwd string, page session.PageOptions) (session.SessionPage, error) {
		if cwd != "" {
			return session.SessionPage{Sessions: []session.Session{{Agent: "codex", ID: "other", Cwd: cwd}}}, nil
		}
		if listErr != nil {
			return session.SessionPage{}, listErr
		}
		if page.Cursor == "" {
			return session.SessionPage{NextCursor: &next}, nil
		}
		if page.Cursor != "more" {
			t.Fatalf("unknown cursor: %s", page.Cursor)
		}
		if cycle {
			return session.SessionPage{NextCursor: &next}, nil
		}
		if !visible {
			return session.SessionPage{}, nil
		}
		return session.SessionPage{Sessions: []session.Session{
			item, item,
			{Agent: "codex", ID: "removed", Cwd: filepath.Join(home, "removed")},
			{Agent: "codex", ID: "relative", Cwd: "."},
		}}, nil
	}
	calls := 0
	var startErr error
	adapter.start = func(cwd, text string, emit func(session.Event) error) error {
		calls++
		if cwd != dir || text != "hello" {
			t.Fatalf("unexpected start %q %q", cwd, text)
		}
		if startErr != nil {
			return startErr
		}
		return emit(session.Event{Type: "session.created", Cwd: cwd, SessionID: "new"})
	}
	h := NewHandler(adapter, "test-token")
	rows := listWorkspaces(t, h, "?cursor=more")
	id := rows[0].HistoryProjectID
	if id == "" || strings.ContainsAny(id, `/\`) || rows[1].HistoryProjectID != id || rows[2].HistoryProjectID != "" || rows[3].HistoryProjectID != "" {
		t.Fatalf("bad rows: %+v", rows)
	}
	path := "projects/" + id + "/sessions"
	if w := projectRequest(h, "POST", path, `{"text":"hello","cwd":"/tmp"}`); w.Code != 400 {
		t.Fatalf("accepted path: %s", w.Body.String())
	}
	if w := projectRequest(h, "POST", path, `{"text":"hello"}`); w.Code != 200 || strings.Contains(w.Body.String(), "independent") {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	startErr = context.DeadlineExceeded
	if w := projectRequest(h, "POST", path, `{"text":"hello"}`); w.Code != 504 || strings.Contains(w.Body.String(), "history_check_failed") {
		t.Fatalf("a native timeout must not be marked safe to retry: %d %s", w.Code, w.Body.String())
	}
	startErr = nil
	visible = false
	checkDenied := func(path string) {
		t.Helper()
		w := projectRequest(h, "POST", path, `{"text":"hello"}`)
		if w.Code != 404 && w.Code != 409 {
			t.Fatalf("unexpected %d %s", w.Code, w.Body.String())
		}
	}
	checkDenied(path)
	checkFailed := func(status int) {
		t.Helper()
		w := projectRequest(h, "POST", path, `{"text":"hello"}`)
		var failure struct{ Code, Error string }
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &failure) != nil || failure.Code != "history_check_failed" || failure.Error == "" {
			t.Fatalf("missing history check failure: %d %s", w.Code, w.Body.String())
		}
	}
	cycle = true
	checkFailed(http.StatusBadGateway)
	cycle = false
	listErr = context.DeadlineExceeded
	checkFailed(http.StatusGatewayTimeout)
	listErr = nil
	if filtered := listWorkspaces(t, h, "?cwd="+url.QueryEscape(home))[0].HistoryProjectID; filtered != "" {
		checkDenied("projects/" + filtered + "/sessions")
	}
	visible = true
	if err := os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	checkDenied(path)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	checkDenied(path)
	if calls != 2 {
		t.Fatalf("started %d times", calls)
	}
}

func TestIndependentReservedForBothAgents(t *testing.T) {
	home := workspaceHome(t)
	base := filepath.Join(home, ".sessionhub")
	managed := filepath.Join(base, "dsh", "20261213-12345678901234567890abcd")
	if err := os.MkdirAll(managed, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, filepath.Dir(managed), managed} {
		if _, err := ConfigureProjects("codex", []string{dir}); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("expected reserved project %q, got %v", dir, err)
		}
	}
	if runtime.GOOS == "windows" {
		managed = strings.ToUpper(managed)
	}
	other := filepath.Join(home, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	adapter := workspaceStub{agent: "dsh"}
	adapter.list = func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{Sessions: []session.Session{
			{ID: "independent", Agent: "dsh", OriginalCwd: managed, Cwd: other},
			{ID: "moved-into-managed", Agent: "dsh", OriginalCwd: other, Cwd: managed},
			{ID: "ordinary", Agent: "dsh", OriginalCwd: home, Cwd: other},
			{ID: "subagent", Agent: "dsh", ReadOnly: true, Cwd: other},
			{ID: "migration", Agent: "dsh", RequiresMigration: true, Cwd: other},
			{ID: "bad-date", Agent: "dsh", Cwd: filepath.Join(base, "dsh", "20260231-12345678901234567890abcd")},
			{ID: "wrong-agent", Agent: "dsh", Cwd: filepath.Join(base, "codex", filepath.Base(managed))},
		}}, nil
	}
	adapter.start = func(cwd, text string, emit func(session.Event) error) error {
		if cwd != other {
			t.Fatalf("expected current %q, got %q", other, cwd)
		}
		return emit(session.Event{Type: "session.created", SessionID: "new", Cwd: cwd})
	}
	h := NewHandler(adapter, "test-token")
	rows := listWorkspaces(t, h, "")
	for _, row := range rows {
		if row.Independent != (row.ID == "independent") || (row.HistoryProjectID != "") != (row.ID == "ordinary") {
			t.Errorf("classified incorrectly: %+v", row)
		}
	}
	if w := projectRequest(h, "POST", "projects/"+rows[2].HistoryProjectID+"/sessions", `{"text":"hello"}`); w.Code != 200 {
		t.Errorf("new in current DSH project: %d %s", w.Code, w.Body.String())
	}
}

func TestHistoryProjectRejectsRedirectToOriginalDirectory(t *testing.T) {
	home := workspaceHome(t)
	dir := filepath.Join(home, "repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	adapter := workspaceStub{agent: "codex"}
	adapter.list = func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{Sessions: []session.Session{{ID: "old", Agent: "codex", Cwd: dir}}}, nil
	}
	adapter.start = func(string, string, func(session.Event) error) error {
		t.Fatal("redirected project should not reach agent")
		return nil
	}
	projects, err := ConfigureProjects("codex", []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandlerWithMailLogin(adapter, "test-token", nil, projects...)
	id := listWorkspaces(t, h, "")[0].HistoryProjectID
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+".moved", dir); err != nil {
		t.Skip(err)
	}
	if redirected := listWorkspaces(t, h, "")[0].HistoryProjectID; redirected != "" {
		t.Fatalf("advertised redirected project: %s", redirected)
	}
	for _, target := range []string{id, projects[0].ID} {
		if w := projectRequest(h, "POST", "projects/"+target+"/sessions", `{"text":"hello"}`); w.Code != 409 {
			t.Fatalf("redirected project returned %d %s", w.Code, w.Body.String())
		}
	}
}
