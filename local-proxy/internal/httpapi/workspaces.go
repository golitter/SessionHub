package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const historyPrefix = "history-"

// Only native creators opt in. The agent and home directory both come from
// the proxy, including when a request is forwarded by the central server.
type workspaces struct {
	assistant  Project
	root       string
	configured []Project
	history    sync.Map // project ID -> Project with its first observed directory identity
}

func newWorkspaces(adapter session.Adapter, configured []Project) *workspaces {
	creator, ok := adapter.(interface {
		session.Creator
		Agent() string
	})
	if !ok {
		return nil
	}
	agent := creator.Agent()
	name := map[string]string{"codex": "Codex", "dsh": "DSH"}[agent]
	base := workspaceBase()
	if name == "" || base == "" {
		return nil
	}
	return &workspaces{
		assistant:  Project{ID: "independent", Agent: agent, Name: name, Independent: true},
		root:       filepath.Join(base, agent),
		configured: configured,
	}
}

func workspaceBase() string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".sessionhub")
}

func reservedDirectory(base, path string) bool {
	rel, err := filepath.Rel(comparablePath(base), comparablePath(path))
	return base != "" && err == nil && filepath.IsLocal(rel)
}

// Some Windows tools return extended-length paths for the same local drive.
func comparablePath(path string) string {
	if runtime.GOOS == "windows" {
		path = filepath.FromSlash(path)
		if len(path) >= 7 && strings.HasPrefix(path, `\\?\`) && path[5:7] == `:\` {
			return path[4:]
		}
	}
	return path
}

func equalPath(a, b string) bool {
	return a == b || (runtime.GOOS == "windows" && strings.EqualFold(comparablePath(a), comparablePath(b)))
}

// Native list entries and turn receipts may differ by a trailing separator.
// Preserve volume roots and avoid rewriting any intermediate path component.
func workspaceCwd(path string) string {
	rootLen := len(filepath.VolumeName(path)) + 1
	for len(path) > rootLen && os.IsPathSeparator(path[len(path)-1]) {
		path = path[:len(path)-1]
	}
	return path
}

func normalizeDirectories(row *session.Session) {
	row.Cwd = workspaceCwd(row.Cwd)
	row.OriginalCwd = workspaceCwd(row.OriginalCwd)
	if row.OriginalCwd == row.Cwd {
		row.OriginalCwd = ""
	}
}

func (ws *workspaces) lookup(id string) Project {
	if id == ws.assistant.ID {
		return ws.assistant
	}
	if p, ok := ws.history.Load(id); ok {
		return p.(Project)
	}
	return Project{}
}

// Never follow a symlink through the managed parents. Use an exclusive
// mkdir for the leaf so even a name collision cannot reuse a workspace.
func (ws *workspaces) allocate(p *Project) error {
	for _, parent := range []string{filepath.Dir(ws.root), ws.root} {
		if err := os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if _, err := directoryInfo(parent); err != nil {
			return err
		}
	}
	var suffix [12]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	p.Cwd = filepath.Join(ws.root, time.Now().Format("20060102")+"-"+hex.EncodeToString(suffix[:]))
	if err := os.Mkdir(p.Cwd, 0700); err != nil {
		return err
	}
	info, err := directoryInfo(p.Cwd)
	p.dir = info
	return err
}

func directoryInfo(path string) (os.FileInfo, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !equalPath(resolved, path) {
		return nil, errors.New("an existing directory without redirection is required")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return nil, errors.New("project directory unavailable")
	}
	return info, nil
}

func (ws *workspaces) independent(row session.Session) bool {
	cwd := row.Cwd
	if row.Agent == "dsh" && row.OriginalCwd != "" {
		cwd = row.OriginalCwd
	}
	name := filepath.Base(cwd)
	if row.Agent != ws.assistant.Agent || len(name) != 8+1+24 || name[8] != '-' || !equalPath(cwd, filepath.Join(ws.root, name)) {
		return false
	}
	_, dateErr := time.Parse("20060102", name[:8])
	_, idErr := hex.DecodeString(name[9:])
	return dateErr == nil && idErr == nil
}

func (ws *workspaces) ordinary(row session.Session) bool {
	if row.Agent != ws.assistant.Agent || row.ID == "" || row.ReadOnly || row.RequiresMigration || !filepath.IsAbs(row.Cwd) {
		return false
	}
	// Managed directories belong to one conversation only, even if the
	// other agent or a moved DSH session happens to use one as its cwd.
	return !reservedDirectory(filepath.Dir(ws.root), row.Cwd)
}

func (ws *workspaces) decorate(rows []session.Session) []session.Session {
	rows = slices.Clone(rows)
	ids := make(map[string]string)
	for i := range rows {
		row := &rows[i]
		normalizeDirectories(row)
		row.HistoryProjectID = ""
		row.Independent = ws.independent(*row)
		if row.Independent || !ws.ordinary(*row) {
			continue
		}
		if id, ok := ids[row.Cwd]; ok {
			row.HistoryProjectID = id
			continue
		}
		ids[row.Cwd] = ""
		info, err := directoryInfo(row.Cwd)
		// A configured path may have been replaced before the first native
		// list. Don't offer that replacement through the history shortcut.
		if err != nil || slices.ContainsFunc(ws.configured, func(p Project) bool {
			return equalPath(p.Cwd, row.Cwd) && !os.SameFile(p.dir, info)
		}) {
			continue
		}
		id := historyPrefix + projectID(row.Agent, row.Cwd)
		first, _ := ws.history.LoadOrStore(id, Project{ID: id, Agent: row.Agent, Cwd: row.Cwd, dir: info})
		if os.SameFile(first.(Project).dir, info) {
			ids[row.Cwd] = id
			row.HistoryProjectID = id
		}
	}
	return rows
}

// A filtered list or an old ID alone cannot grant access. Recheck the
// unfiltered native list, including projects beyond its first page.
func (ws *workspaces) recheck(ctx context.Context, adapter session.Adapter, project Project) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	page := session.PageOptions{Limit: 100}
	seen := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := adapter.ListSessions(ctx, "", page)
		if err != nil {
			return err
		}
		for _, row := range result.Sessions {
			normalizeDirectories(&row)
			if equalPath(row.Cwd, project.Cwd) && ws.ordinary(row) && !ws.independent(row) {
				return ctx.Err()
			}
		}
		if result.NextCursor == nil || *result.NextCursor == "" {
			return session.ErrNotFound
		}
		page.Cursor = *result.NextCursor
		if seen[page.Cursor] {
			return errors.New("native session list returned a repeating cursor")
		}
		seen[page.Cursor] = true
	}
}
