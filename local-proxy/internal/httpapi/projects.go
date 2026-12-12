package httpapi

import (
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
	ID    string `json:"id"`
	Name  string `json:"name"`
	Agent string `json:"agent"`
	Cwd   string `json:"cwd"`
	dir   os.FileInfo
}

// Resolve the operator's choices once. A browser may select one of these
// IDs but never supplies a path to the agent.
func ConfigureProjects(agent string, dirs []string) ([]Project, error) {
	projects := make([]Project, 0, len(dirs))
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			return nil, errors.New("-project requires an existing directory")
		}
		cwd, err := filepath.Abs(dir)
		if err == nil {
			cwd, err = filepath.EvalSymlinks(cwd)
		}
		if err != nil {
			return nil, fmt.Errorf("-project %q: %w", dir, err)
		}
		info, err := os.Stat(cwd)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("-project %q must be an existing directory", dir)
		}
		for _, previous := range projects {
			if os.SameFile(info, previous.dir) {
				return nil, fmt.Errorf("duplicate -project directory %q", dir)
			}
		}
		digest := sha256.Sum256([]byte(agent + "\x00" + cwd))
		projects = append(projects, Project{
			ID: hex.EncodeToString(digest[:16]), Name: filepath.Base(cwd),
			Agent: agent, Cwd: cwd, dir: info,
		})
	}
	return projects, nil
}

func (a *api) listProjects(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string][]Project{"projects": a.projects})
}

func (a *api) start(w http.ResponseWriter, r *http.Request) {
	var project Project
	for _, p := range a.projects {
		if p.ID == r.PathValue("id") {
			project = p
			break
		}
	}
	if project.ID == "" {
		writeError(w, http.StatusNotFound, "unknown project")
		return
	}
	input := readMessage(w, r)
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
	info, err := os.Stat(project.Cwd)
	if err != nil || !os.SameFile(info, project.dir) {
		writeError(w, http.StatusConflict, "the configured project directory changed or is unavailable")
		return
	}

	var id string
	err = streamTurn(w, r, "", func(emit func(session.Event) error) error {
		return adapter.StartSession(r.Context(), project.Cwd, input.text, func(event session.Event) error {
			if id == "" {
				if event.Type != "session.created" || strings.TrimSpace(event.SessionID) == "" || event.Cwd != project.Cwd {
					return errors.New("the agent did not confirm the requested project")
				}
				if !a.reserve(&messageInput{sessionID: event.SessionID}, false) {
					return session.ErrBusy
				}
				id = event.SessionID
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
