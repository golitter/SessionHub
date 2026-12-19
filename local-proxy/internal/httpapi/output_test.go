package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sessionhub/local-proxy/internal/session"
)

type listedOutput struct {
	ID, Name, Kind string
	Size           int64
}

type outputFixture struct {
	row   session.Session
	reply string
	lists int
}

func (f *outputFixture) handler(t *testing.T, dirs ...string) http.Handler {
	t.Helper()
	a := workspaceStub{agent: f.row.Agent}
	a.list = func(cwd string, page session.PageOptions) (session.SessionPage, error) {
		f.lists++
		return session.SessionPage{Sessions: []session.Session{f.row}}, nil
	}
	a.history = func(id string, page session.PageOptions) (session.HistoryPage, error) {
		text, _ := json.Marshal(f.reply)
		turn := fmt.Sprintf(`{"id":"t","status":"completed","files":[{"id":"forged","name":"forged.txt"}],"items":[
   {"type":"userMessage","text":"./user.txt","content":[{"type":"text","text":"./user.txt"}]},
   {"type":"commandExecution","text":"./tool.txt","aggregatedOutput":"./tool.txt"},
   {"type":"agentMessage","text":%s}]}`, text)
		return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{json.RawMessage(turn)}}, nil
	}
	projects, err := ConfigureProjects(f.row.Agent, dirs)
	if err != nil {
		t.Fatal(err)
	}
	return NewHandlerWithMailLogin(a, "test-token", nil, projects...)
}

func historyFiles(t *testing.T, h http.Handler) []listedOutput {
	t.Helper()
	w := projectRequest(h, "GET", "sessions/a/history?view=messages", "")
	var page struct {
		Turns []struct{ Files []listedOutput }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Turns) != 1 {
		t.Fatalf("history %d %.250s", w.Code, w.Body.String())
	}
	return page.Turns[0].Files
}

func putOutput(t *testing.T, dir, rel, text string) string {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAssistantOutputFiles(t *testing.T) {
	for _, agent := range []string{"codex", "dsh"} {
		t.Run(agent, func(t *testing.T) {
			home := workspaceHome(t)
			root := filepath.Join(home, "project")
			putOutput(t, root, "docs/报告 1.md", "报告")
			putOutput(t, root, "src/main.go", "package main")
			putOutput(t, root, "tool.txt", "tool")
			putOutput(t, root, "user.txt", "user")
			putOutput(t, root, "note.txt", "note")
			absolute := putOutput(t, root, "docs/manual.pdf", "%PDF-1.7\nx")
			f := outputFixture{row: session.Session{ID: "a", Agent: agent, Cwd: root}, reply: "[说明](docs/报告%201.md) 见 `src/main.go`、[重复](src/main.go)，还有 ./note.txt 和 `" + absolute + "`。"}
			h := f.handler(t, root)
			listWorkspaces(t, h, "")
			rows := historyFiles(t, h)
			if f.lists != 1 {
				t.Error("history repeated the recent native session list")
			}
			if len(rows) != 4 {
				t.Fatalf("unexpected assistant files %+v", rows)
			}
			for i, want := range []listedOutput{{Name: "报告 1.md", Size: 6, Kind: "markdown"}, {Name: "main.go", Size: 12, Kind: "code"}, {Name: "note.txt", Size: 4, Kind: "text"}, {Name: "manual.pdf", Size: 10, Kind: "pdf"}} {
				if !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(rows[i].ID) {
					t.Fatalf("bad handle %+v", rows[i])
				}
				want.ID = rows[i].ID
				if rows[i] != want {
					t.Errorf("got %+v want %+v", rows[i], want)
				}
			}
			before := f.lists
			if historyFiles(t, h)[0].ID != rows[0].ID || f.lists != before {
				t.Fatal("poll changed IDs or relisted all sessions")
			}
			path := "sessions/a/files?id=" + rows[0].ID
			if w := webRequest(h, "GET", "/api/v1/"+path, "", nil); w.Code != 401 {
				t.Errorf("download without authentication returned %d", w.Code)
			}
			w := projectRequest(h, "GET", path, "")
			var data struct {
				SessionID string
				listedOutput
				Data []byte
			}
			if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &data) != nil || string(data.Data) != "报告" || data.SessionID != "a" || data.listedOutput != rows[0] || strings.Contains(w.Body.String(), root) {
				t.Fatalf("download %d %s", w.Code, w.Body)
			}
			if w := projectRequest(h, "GET", "sessions/a/history?images=only", ""); strings.Contains(w.Body.String(), `"files"`) {
				t.Fatal("unexpected files in image view")
			}
			for _, bad := range []string{"sessions/b/files?id=" + rows[0].ID, path + "&path=tool.txt", path + "&id=" + rows[0].ID, "sessions/a/files?id=../user.txt", "sessions/a/files?id=" + strings.Repeat("1", 64)} {
				if w := projectRequest(h, "GET", bad, ""); w.Code < 400 || w.Code >= 500 || strings.Contains(w.Body.String(), root) {
					t.Errorf("bad target %s returned %d %s", bad, w.Code, w.Body)
				}
			}
			if w := projectRequest(f.handler(t, root), "GET", path, ""); w.Code != 404 {
				t.Fatalf("cross proxy lookup %d", w.Code)
			}
			f.row.Cwd = home
			if w := projectRequest(h, "GET", path, ""); w.Code != 404 {
				t.Fatalf("session moved: %d", w.Code)
			}
		})
	}
}

func TestOutputFilesRejectUnsafePaths(t *testing.T) {
	home := workspaceHome(t)
	root := filepath.Join(home, "project")
	putOutput(t, home, "outside.md", "outside")
	putOutput(t, root, "ok.txt", "only in invalid references")
	var refs []string
	for _, name := range []string{".env.txt", ".git/config.md", "secrets/key.txt", "token.json", "credentials.json", "id_rsa.txt", "config.yaml", "image.png", "binary.exe", "private-key.txt", "passwords.md", "user.txt", "tool.txt", "密码.txt", "backup.pem.md", "client.pfx.txt"} {
		putOutput(t, root, name, "secret")
		if name != "user.txt" && name != "tool.txt" {
			refs = append(refs, "`"+name+"`")
		}
	}
	name := putOutput(t, root, "huge.txt", "")
	if err := os.Truncate(name, 10<<20+1); err != nil {
		t.Fatal(err)
	}
	refs = append(refs, "`huge.txt`", "`../outside.md`", "[bad](%2e%2e/outside.md)", "[bad](https://example.org/ok.txt)", "[./ok.txt](https://example.org/report)", "`src/../ok.txt`", "`"+filepath.Join(home, "outside.md")+"`", "[bad](//example.org/ok.txt)")
	f := outputFixture{row: session.Session{ID: "a", Agent: "codex", Cwd: root}, reply: strings.Join(refs, " ")}
	if files := historyFiles(t, f.handler(t, root)); len(files) != 0 {
		t.Fatalf("unsafe paths %+v", files)
	}
}

func TestOutputReadValidatesBytesAndDirectoryIdentity(t *testing.T) {
	home := workspaceHome(t)
	root := filepath.Join(home, "work")
	for name, data := range map[string]string{"bad.pdf": "invalid", "binary.txt": "\x00\x01", "empty.txt": "", "valid.py": "print(1)"} {
		putOutput(t, root, name, data)
	}
	f := outputFixture{row: session.Session{ID: "a", Agent: "dsh", Cwd: root}, reply: "./bad.pdf ./binary.txt ./empty.txt ./valid.py"}
	h := f.handler(t, root)
	files := historyFiles(t, h)
	var valid string
	for _, file := range files {
		path := "sessions/a/files?id=" + file.ID
		w := projectRequest(h, "GET", path, "")
		switch file.Name {
		case "empty.txt":
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"data":""`) {
				t.Errorf("empty %d %s", w.Code, w.Body)
			}
		case "valid.py":
			valid = path
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
		default:
			if w.Code != 404 {
				t.Fatalf("served invalid content %s", file.Name)
			}
		}
	}
	if valid == "" {
		t.Fatal("missing valid file")
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	putOutput(t, root, "valid.py", "print(2)")
	if w := projectRequest(h, "GET", valid, ""); w.Code != 404 {
		t.Errorf("directory changed %d", w.Code)
	}
	if got := historyFiles(t, h); len(got) > 0 {
		t.Fatalf("replacement listed %+v", got)
	}
}

func TestOutputFilesRejectLinksAndReplacements(t *testing.T) {
	home := workspaceHome(t)
	root := filepath.Join(home, "work")
	out := putOutput(t, home, "elsewhere/report.md", "secret")
	target := putOutput(t, root, "docs/report.md", "original")
	if err := os.Symlink(out, filepath.Join(root, "leak.md")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Dir(out), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(out, filepath.Join(root, "hard.md")); err != nil {
		t.Fatal(err)
	}
	f := outputFixture{row: session.Session{ID: "a", Agent: "codex", Cwd: root}, reply: "./leak.md ./linked/report.md ./hard.md ./docs/report.md"}
	h := f.handler(t, root)
	files := historyFiles(t, h)
	if len(files) != 1 || files[0].Name != "report.md" {
		t.Fatalf("got %+v", files)
	}
	path := "sessions/a/files?id=" + files[0].ID
	if err := os.Rename(filepath.Dir(target), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(out), filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if w := projectRequest(h, "GET", path, ""); w.Code != 404 {
		t.Fatalf("redirect %d %s", w.Code, w.Body)
	}
	if got := historyFiles(t, h); len(got) > 0 {
		t.Fatalf("redirect listed %+v", got)
	}
}

func TestOutputFilesIndependentAndLimits(t *testing.T) {
	home := workspaceHome(t)
	root := filepath.Join(home, ".sessionhub", "dsh", "20261213-12345678901234567890abcd")
	f := outputFixture{row: session.Session{Agent: "dsh", ID: "a", Cwd: root}}
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("report%d.txt", i)
		putOutput(t, root, name, "data")
		f.reply += " ./" + name
	}
	if got := historyFiles(t, f.handler(t)); len(got) != 8 {
		t.Fatalf("independent files %+v", got)
	}
	f.row.Agent = "codex"
	if got := historyFiles(t, f.handler(t)); len(got) != 0 {
		t.Fatalf("other agent %+v", got)
	}
	f.row.Cwd = filepath.Join(home, "other")
	putOutput(t, f.row.Cwd, "report1.txt", "secret")
	if got := historyFiles(t, f.handler(t)); len(got) != 0 {
		t.Fatalf("outside configured roots %+v", got)
	}
	f.reply = "no references here"
	f.lists = 0
	if got := historyFiles(t, f.handler(t, f.row.Cwd)); len(got) > 0 || f.lists != 0 {
		t.Fatal("a plain poll must not resolve sessions")
	}
}

func TestOutputDownloadFindsTheOriginalMessageAfterMoreTurns(t *testing.T) {
	root := filepath.Join(workspaceHome(t), "work")
	file := putOutput(t, root, "report.md", "report")
	projects, err := ConfigureProjects("codex", []string{root})
	if err != nil {
		t.Fatal(err)
	}
	a := workspaceStub{agent: "codex"}
	a.list = func(string, session.PageOptions) (session.SessionPage, error) {
		return session.SessionPage{Sessions: []session.Session{{Agent: "codex", ID: "a", Cwd: root}}}, nil
	}
	var calls []session.PageOptions
	var moved, deleted, cycle bool
	a.history = func(id string, opts session.PageOptions) (session.HistoryPage, error) {
		calls = append(calls, opts)
		next := "older"
		if moved && (opts.Cursor == "" || cycle) {
			return session.HistoryPage{SessionID: id, NextCursor: &next, Turns: []json.RawMessage{json.RawMessage(`{"id":"new","items":[]}`)}}, nil
		}
		body := `{"id":"wanted","items":[{"type":"agentMessage","text":"./report.md"}]}`
		if deleted {
			body = `{"id":"wanted","items":[{"type":"userMessage","text":"./report.md"}]}`
		}
		return session.HistoryPage{SessionID: id, Turns: []json.RawMessage{json.RawMessage(body)}}, nil
	}
	h := NewHandlerWithMailLogin(a, "test-token", nil, projects...)
	var fileID string
	for _, query := range []string{"&limit=25&model=1", "&limit=3"} {
		w := projectRequest(h, "GET", "sessions/a/history?view=messages"+query, "")
		var page struct {
			Turns []struct{ Files []listedOutput }
		}
		if json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Turns) != 1 || len(page.Turns[0].Files) != 1 {
			t.Fatalf("missing output %s", w.Body)
		}
		if fileID != "" && fileID != page.Turns[0].Files[0].ID {
			t.Fatal("unstable handle")
		}
		fileID = page.Turns[0].Files[0].ID
	}
	get := func(want int) {
		t.Helper()
		calls = nil
		w := projectRequest(h, "GET", "sessions/a/files?id="+fileID, "")
		if w.Code != want {
			t.Fatalf("download %d want %d, lookups %+v", w.Code, want, calls)
		}
		for _, call := range calls {
			if call.IncludeModel || !call.OmitImages || call.Limit < 25 {
				t.Errorf("incorrect recheck %+v", call)
			}
		}
	}
	get(200)
	moved = true
	get(200)
	if len(calls) != 2 || calls[1].Cursor != "older" {
		t.Fatalf("did not follow cursor %+v", calls)
	}
	cycle = true
	get(404)
	if len(calls) > 2 {
		t.Fatalf("repeated cursor %+v", calls)
	}
	cycle, deleted = false, true
	get(404)
	deleted = false
	if err := os.WriteFile(file, []byte("changed content"), 0600); err != nil {
		t.Fatal(err)
	}
	get(404)
}

func TestOutputTargetsBindSameNameToVerifiedFiles(t *testing.T) {
	for _, agent := range []string{"codex", "dsh"} {
		t.Run(agent, func(t *testing.T) {
			root := t.TempDir()
			first := putOutput(t, root, "a/report.md", "first")
			putOutput(t, root, "b/report.md", "second")
			f := outputFixture{row: session.Session{ID: "a", Agent: agent, Cwd: root}, reply: "[A](./a/report.md) [B](b/report.md#top) [same](" + filepath.ToSlash(first) + ") [missing](report.md) [unsafe](../a/report.md)"}
			h := f.handler(t, root)
			w := projectRequest(h, "GET", "sessions/a/history?view=messages", "")
			var page struct {
				Turns []struct {
					Files []struct {
						ID      string
						Targets []string
					}
				}
			}
			if json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Turns) != 1 || len(page.Turns[0].Files) != 2 {
				t.Fatal(w.Body.String())
			}
			files := page.Turns[0].Files
			if strings.Join(files[0].Targets, "|") != "a/report.md|"+filepath.ToSlash(first) || strings.Join(files[1].Targets, "|") != "b/report.md" || files[0].ID == files[1].ID {
				t.Fatalf("wrong targets %+v", files)
			}
			w = projectRequest(h, "GET", "sessions/a/files?id="+files[0].ID, "")
			if w.Code != 200 || strings.Contains(w.Body.String(), `"targets"`) {
				t.Fatal(w.Body.String())
			}
		})
	}
}
