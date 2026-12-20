package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	Cwd         string `json:"cwd"`
	Independent bool   `json:"independent,omitempty"`
	dir         os.FileInfo
}

func projectID(agent, cwd string) string {
	digest := sha256.Sum256([]byte(agent + "\x00" + cwd))
	return hex.EncodeToString(digest[:16])
}

func (p Project) unchanged() bool {
	info, err := directoryInfo(p.Cwd)
	return err == nil && os.SameFile(info, p.dir)
}

// Resolve the operator's choices once. A browser may select one of these
// IDs but never supplies a path to the agent.
func ConfigureProjects(agent string, dirs []string) ([]Project, error) {
	base := workspaceBase()
	projects := make([]Project, 0, len(dirs))
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			return nil, errors.New("-project requires an existing directory")
		}
		absolute, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("-project %q: %w", dir, err)
		}
		cwd, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			return nil, fmt.Errorf("-project %q: %w", dir, err)
		}
		if reservedDirectory(base, absolute) || reservedDirectory(base, cwd) {
			return nil, fmt.Errorf("-project %q: ~/.sessionhub is reserved for independent sessions", dir)
		}
		info, err := os.Stat(cwd)
		// Windows can defer reading a directory's file ID until the first
		// SameFile call. Capture it now, before the first list or POST.
		if err != nil || !info.IsDir() || !os.SameFile(info, info) {
			return nil, fmt.Errorf("-project %q must be an existing directory", dir)
		}
		for _, previous := range projects {
			if os.SameFile(info, previous.dir) {
				return nil, fmt.Errorf("duplicate -project directory %q", dir)
			}
		}
		projects = append(projects, Project{
			ID: projectID(agent, cwd), Name: filepath.Base(cwd),
			Agent: agent, Cwd: cwd, dir: info,
		})
	}
	return projects, nil
}

func (a *api) listProjects(w http.ResponseWriter, _ *http.Request) {
	available := make([]Project, 0, len(a.projects))
	for _, p := range a.projects {
		if p.unchanged() {
			available = append(available, p)
		}
	}
	result := map[string]any{"projects": available}
	if a.workspaces != nil {
		result["recovery"] = true
		result["activity"] = true
		result["approvals"] = true
		result["assistants"] = []Project{a.workspaces.assistant}
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *api) start(w http.ResponseWriter, r *http.Request) {
	var project Project
	for _, p := range a.projects {
		if p.ID == r.PathValue("id") {
			project = p
			break
		}
	}
	if project.ID == "" && a.workspaces != nil {
		project = a.workspaces.lookup(r.PathValue("id"))
	}
	if project.ID == "" {
		writeError(w, http.StatusNotFound, "unknown project")
		return
	}
	input := a.readMessage(w, r, "projects")
	if input == nil {
		return
	}
	if input.requestID != nil || r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "provide only the first message text")
		return
	}
	adapter, ok := a.adapter.(session.Creator)
	if !ok {
		writeError(w, http.StatusNotImplemented, "this agent cannot create sessions")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	if project.Independent {
		if err := a.workspaces.allocate(&project); err != nil {
			writeError(w, http.StatusConflict, "cannot create a private assistant directory")
			return
		}
	} else if strings.HasPrefix(project.ID, historyPrefix) {
		if err := a.workspaces.recheck(r.Context(), a.adapter, project); err != nil {
			// The native creator has not run yet. A client can safely retry
			// this lookup failure without creating a duplicate session.
			status := errorStatus(err)
			if status == http.StatusBadGateway || status == http.StatusGatewayTimeout {
				writeJSON(w, status, map[string]string{"code": "history_check_failed", "error": err.Error()})
			} else {
				writeError(w, status, err.Error())
			}
			return
		}
	}
	if !project.unchanged() {
		writeError(w, http.StatusConflict, "the project directory changed or is unavailable")
		return
	}

	var id string
	err := a.streamTurn(w, r, "", input.approvals, input.activity, input.recovery, func(ctx context.Context, emit func(session.Event) error) error {
		return adapter.StartSession(session.WithImages(ctx, input.images), project.Cwd, input.text, func(event session.Event) error {
			if id == "" {
				if event.Type != "session.created" || strings.TrimSpace(event.SessionID) == "" || event.Cwd != project.Cwd || !project.unchanged() {
					return errors.New("the agent did not confirm the requested project")
				}
				if !a.reserve(&messageInput{sessionID: event.SessionID}, false) {
					return session.ErrBusy
				}
				id = event.SessionID
				event.Independent = project.Independent
			}
			return emit(event)
		})
	})
	if id != "" {
		a.release(id)
	}
	if err != nil {
		writeResult(w, nil, err)
	}
}
