package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sessionhub/internal/bridge"
	"sessionhub/local-proxy/internal/session"
)

const maxOutputBytes = 10 << 20

type outputFile struct {
	Targets []string `json:"targets,omitempty"`
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Size    int64    `json:"size"`
	Kind    string   `json:"kind"`
}

type outputKey struct{ session, turn, root, path string }
type outputGrant struct {
	outputFile
	key       outputKey
	page      session.PageOptions
	dir, file os.FileInfo
}

type outputLocation struct {
	row   session.Session
	until time.Time
}

// Handles belong to a single instance of NewRoutes (one proxy and agent).
// Keep bounded metadata only. No document bytes or message text are cached.
type outputStore struct {
	mu        sync.Mutex
	locations map[string]outputLocation
	ids       map[outputKey]string
	grants    map[string]outputGrant
	order     []string
}

func sameOutput(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Reuse the native list the browser already requested. Store only the
// fields needed to resolve the session's directory, never its title.
func (s *outputStore) observe(rows []session.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := time.Now().Add(30 * time.Second)
	for _, row := range rows {
		if s.locations == nil || len(s.locations) >= 512 {
			s.locations = make(map[string]outputLocation)
		}
		s.locations[row.ID] = outputLocation{session.Session{
			ID: row.ID, Agent: row.Agent, Cwd: row.Cwd, OriginalCwd: row.OriginalCwd,
			ReadOnly: row.ReadOnly, RequiresMigration: row.RequiresMigration,
		}, until}
	}
}

func (s *outputStore) grant(key outputKey, page session.PageOptions, dir, file os.FileInfo) outputFile {
	// A three-turn poll must not narrow the window originally associated
	// with a card. Verification needs only text, never images or model data.
	page = session.PageOptions{
		Cursor: page.Cursor, Limit: min(100, max(session.DefaultPageSize, page.Limit)), OmitImages: true,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = make(map[outputKey]string)
		s.grants = make(map[string]outputGrant)
	}
	if old, ok := s.grants[s.ids[key]]; ok && os.SameFile(old.dir, dir) && sameOutput(old.file, file) {
		page.Limit = max(page.Limit, old.page.Limit)
		if page.Cursor == "" {
			page.Cursor = old.page.Cursor
		}
		old.page = page
		s.grants[old.ID] = old
		return old.outputFile
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return outputFile{}
	}
	if len(s.order) >= 2048 {
		id := s.order[0]
		s.order = s.order[1:]
		old := s.grants[id]
		if s.ids[old.key] == id {
			delete(s.ids, old.key)
		}
		delete(s.grants, id)
	}
	info := outputFile{ID: hex.EncodeToString(secret[:]), Name: filepath.Base(key.path), Size: file.Size(), Kind: outputKind(key.path)}
	s.order = append(s.order, info.ID)
	s.ids[key] = info.ID
	s.grants[info.ID] = outputGrant{info, key, page, dir, file}
	return info
}

// A native working directory alone is not file access authorization.
// Match an explicit project or the owning assistant's independent directory.
func (a *api) outputProject(row session.Session) Project {
	normalizeDirectories(&row)
	if row.ReadOnly || row.RequiresMigration || row.Cwd == "" || row.ID == "" {
		return Project{}
	}
	if a.workspaces != nil {
		if row.Agent != a.workspaces.assistant.Agent {
			return Project{}
		}
		if a.workspaces.independent(row) {
			if row.OriginalCwd != "" {
				return Project{}
			}
			dir, err := directoryInfo(row.Cwd)
			if err == nil {
				return Project{Cwd: row.Cwd, Agent: row.Agent, dir: dir, Independent: true}
			}
			return Project{}
		}
	}
	for _, p := range a.projects {
		if p.Agent == row.Agent && equalPath(p.Cwd, row.Cwd) {
			return p
		}
	}
	return Project{}
}

// Native history omits the working directory. Resolve it lazily only for
// assistant messages containing plausible references. Never rely on the
// short poll cache to authorize a download.
func (a *api) lookupOutputProject(ctx context.Context, id string, fresh bool) Project {
	s := &a.outputs
	if !fresh {
		s.mu.Lock()
		loc := s.locations[id]
		s.mu.Unlock()
		if time.Now().Before(loc.until) {
			return a.outputProject(loc.row)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	opts := session.PageOptions{Limit: 100}
	seen := make(map[string]bool)
	for len(seen) < 10 && !seen[opts.Cursor] && ctx.Err() == nil {
		seen[opts.Cursor] = true
		page, err := a.adapter.ListSessions(ctx, "", opts)
		if err != nil {
			break
		}
		for _, row := range page.Sessions {
			if row.ID == id {
				s.observe([]session.Session{row})
				return a.outputProject(row)
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		opts.Cursor = *page.NextCursor
	}
	return Project{}
}

func openOutputRoot(p Project) *os.File {
	if p.dir == nil || !p.unchanged() {
		return nil
	}
	dir, err := openOutputDirectory(p.Cwd)
	if err != nil {
		return nil
	}
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, p.dir) {
		dir.Close()
		return nil
	}
	return dir
}

type outputListing struct {
	api      *api
	ctx      context.Context
	id       string
	page     session.PageOptions
	checked  bool
	project  Project
	root     *os.File
	attempts int
}

func (l *outputListing) close() {
	if l.root != nil {
		l.root.Close()
	}
}

func (l *outputListing) add(turn, text string, files []outputFile) []outputFile {
	if l == nil || turn == "" || len(turn) > 256 || len(l.id) > 512 || len(l.page.Cursor) > 4096 ||
		len(files) >= maxTurnFiles || l.attempts >= 256 || (l.checked && l.root == nil) {
		return files
	}
	for _, raw := range outputPaths(text) {
		if !l.checked {
			l.checked = true
			l.project = l.api.lookupOutputProject(l.ctx, l.id, false)
			l.root = openOutputRoot(l.project)
		}
		if l.root == nil || l.ctx.Err() != nil || len(files) >= maxTurnFiles || l.attempts >= 256 {
			break
		}
		path := relativeOutput(l.project.Cwd, raw)
		if path == "" {
			continue
		}
		l.attempts++
		// The file name and its metadata must not retain the message
		// containing the original path substring.
		path = strings.Clone(path)
		f := openOutputAt(l.root, path)
		if f == nil {
			continue
		}
		info, err := f.Stat()
		f.Close()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxOutputBytes {
			continue
		}
		key := outputKey{l.id, turn, l.project.Cwd, path}
		file := l.api.outputs.grant(key, l.page, l.project.dir, info)
		if file.ID == "" {
			continue
		}
		// Bind the spelling in the reply to this handle, never just its
		// basename. Keep aliases on the history copy only, not in the grant.
		target := strings.TrimPrefix(filepath.ToSlash(raw), "./")
		index := slices.IndexFunc(files, func(prior outputFile) bool { return prior.ID == file.ID })
		if index < 0 {
			file.Targets = []string{target}
			files = append(files, file)
		} else if len(files[index].Targets) < maxTurnPaths && !slices.Contains(files[index].Targets, target) {
			files[index].Targets = append(files[index].Targets, target)
		}
	}
	return files
}

func (a *api) stillReferenced(ctx context.Context, g outputGrant) bool {
	// The native page can move as new turns arrive. Follow its continuation
	// within a bounded read budget and fail closed on ambiguous history.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	opts := g.page
	seen := make(map[string]bool)
	for len(seen) < 4 && !seen[opts.Cursor] && ctx.Err() == nil {
		seen[opts.Cursor] = true
		page, err := a.adapter.ReadSessionHistory(ctx, g.key.session, opts)
		if err != nil || page.SessionID != g.key.session {
			return false
		}
		for _, raw := range page.Turns {
			var turn messageTurn
			if json.Unmarshal(raw, &turn) == nil && turn.ID == g.key.turn {
				return referencesOutput(turn, g.key)
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		opts.Cursor = *page.NextCursor
	}
	return false
}

func referencesOutput(turn messageTurn, key outputKey) bool {
	for _, item := range turn.Items {
		var msg struct{ Type, Text string }
		if json.Unmarshal(item, &msg) != nil || msg.Type != "agentMessage" {
			continue
		}
		for _, ref := range outputPaths(msg.Text) {
			if relativeOutput(key.root, ref) == key.path {
				return true
			}
		}
	}
	return false
}

func (a *api) readOutput(ctx context.Context, g outputGrant) []byte {
	p := a.lookupOutputProject(ctx, g.key.session, true)
	if p.dir == nil || !equalPath(p.Cwd, g.key.root) || !os.SameFile(p.dir, g.dir) || !a.stillReferenced(ctx, g) {
		return nil
	}
	root := openOutputRoot(p)
	if root == nil {
		return nil
	}
	defer root.Close()
	f := openOutputAt(root, g.key.path)
	if f == nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !sameOutput(info, g.file) || ctx.Err() != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, g.Size+1))
	if err != nil || int64(len(data)) != g.Size {
		return nil
	}
	after, err := f.Stat()
	if err != nil || !sameOutput(after, g.file) {
		return nil
	}
	if g.Kind == "pdf" {
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return nil
		}
	} else if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	return data
}

func (a *api) output(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !bridge.ValidFileQuery(r.URL.RawQuery) {
		writeError(w, 400, "provide one file ID")
		return
	}
	id := strings.TrimPrefix(r.URL.RawQuery, "id=")
	sessionID := r.PathValue("id")
	a.outputs.mu.Lock()
	g, ok := a.outputs.grants[id]
	a.outputs.mu.Unlock()
	if ok && g.key.session == sessionID {
		if data := a.readOutput(r.Context(), g); data != nil {
			writeJSON(w, 200, struct {
				outputFile
				SessionID string `json:"sessionId"`
				Data      []byte `json:"data"`
			}{g.outputFile, sessionID, data})
			return
		}
	}
	writeError(w, 404, "文件不可用，请刷新会话后重试。")
}
