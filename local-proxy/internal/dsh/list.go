package dsh

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

type summary struct {
	ID          string      `json:"sessionId"`
	Cwd         string      `json:"cwd"`
	UpdatedAt   int64       `json:"updatedAt"`
	Projections projections `json:"projections"`
}

type projections struct {
	Kind   string `json:"kind"`
	Values struct {
		WorkingDirectory string `json:"workingDirectory"`
		Title            string `json:"title"`
		ModelSelection   struct {
			LastUsed struct {
				Provider string `json:"provider"`
			} `json:"lastUsed"`
		} `json:"modelSelection"`
	} `json:"values"`
}

// The header retains the creation directory after a working_directory change.
func (s summary) directory() string {
	if current := s.Projections.Values.WorkingDirectory; current != "" {
		return current
	}
	return s.Cwd
}

// DSH 0.2.2-rc.5 returns all visible summaries in activity order.
func (a *Adapter) summaries(ctx context.Context) ([]summary, error) {
	var result struct {
		Items []summary `json:"items"`
	}
	if err := a.call(ctx, "session/list", struct{}{}, &result); err != nil {
		return nil, err
	}
	if result.Items == nil {
		return nil, errors.New("DSH returned no session list")
	}
	return result.Items, nil
}

func (a *Adapter) ListSessions(ctx context.Context, cwd string, page session.PageOptions) (session.SessionPage, error) {
	if cwd != "" {
		absolute, err := filepath.Abs(cwd)
		if err != nil {
			return session.SessionPage{}, err
		}
		cwd = absolute
	}
	items, err := a.summaries(ctx)
	if err != nil {
		return session.SessionPage{}, err
	}
	result := session.SessionPage{Sessions: []session.Session{}}
	// Use the last native ID as an exclusive cursor so a new session at the
	// front of the list does not repeat the last item on the previous page.
	cursor := page.Cursor
	for _, item := range items {
		current := item.directory()
		if cwd != "" {
			path := filepath.Clean(current)
			if path != cwd && !(runtime.GOOS == "windows" && strings.EqualFold(path, cwd)) {
				continue
			}
		}
		if cursor != "" {
			if cursor == item.ID {
				cursor = ""
			}
			continue
		}
		if page.Limit > 0 && len(result.Sessions) == page.Limit {
			result.NextCursor = &result.Sessions[len(result.Sessions)-1].ID
			break
		}
		values := item.Projections.Values
		title := values.Title
		if title == "" {
			title = item.ID
		}
		entry := session.Session{
			ID: item.ID, Agent: "dsh", Cwd: current, Title: title,
			ModelProvider: values.ModelSelection.LastUsed.Provider, UpdatedAt: item.UpdatedAt / 1000,
		}
		if current != item.Cwd {
			entry.OriginalCwd = item.Cwd
		}
		result.Sessions = append(result.Sessions, entry)
	}
	if cursor != "" {
		return session.SessionPage{}, fmt.Errorf("%w: unknown DSH list cursor", session.ErrInvalid)
	}
	return result, nil
}
