package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"sessionhub/local-proxy/internal/session"
)

type summary struct {
	ID           string      `json:"sessionId"`
	Origin       string      `json:"origin"`
	FormatStatus string      `json:"formatStatus"`
	ParentID     string      `json:"parentSessionId"`
	Blank        bool        `json:"blank"`
	Running      *bool       `json:"running"`
	Cwd          string      `json:"cwd"`
	UpdatedAt    int64       `json:"updatedAt"`
	Projections  projections `json:"projections"`
}

type subagentParents map[string]string

type projections struct {
	Kind    string `json:"kind"`
	AsOfSeq *int64 `json:"asOfSeq"`
	Values  struct {
		WorkingDirectory string `json:"workingDirectory"`
		Title            string `json:"title"`
		Inbox            struct {
			NextTurn []json.RawMessage `json:"next-turn"`
			NextStep []json.RawMessage `json:"next-step"`
		} `json:"inbox"`
		UserQuestions struct {
			Active []struct{ State string } `json:"active"`
		} `json:"userQuestions"`
		Permissions struct {
			CurrentValue string `json:"currentValue"`
		} `json:"permissions"`
		ModelSelection struct {
			LastUsed struct {
				Provider        string `json:"provider"`
				Model           string `json:"model"`
				ReasoningEffort string `json:"reasoningEffort"`
			} `json:"lastUsed"`
		} `json:"modelSelection"`
	} `json:"values"`
}

func (a *Adapter) runStatus(s summary) string {
	live := s.Projections.Kind == "sequenced"
	values := s.Projections.Values
	if s.Running != nil && *s.Running {
		if _, pending := a.approving.Load(s.ID); pending {
			return "approval"
		}
		if live {
			for _, q := range values.UserQuestions.Active {
				if q.State == "open" {
					return "waiting"
				}
			}
		}
		return "running"
	}
	if live && len(values.Inbox.NextTurn)+len(values.Inbox.NextStep) != 0 {
		return "queued"
	}
	if s.Running != nil {
		return "idle"
	}
	return ""
}

// Cached projections have a different sequence space from live snapshots.
func (p projections) modelSeq() *int64 {
	if p.Kind != "sequenced" || p.Values.ModelSelection.LastUsed.Model == "" {
		return nil
	}
	return p.AsOfSeq
}

// The header retains the creation directory after a working_directory change.
func (s summary) directory() string {
	if current := s.Projections.Values.WorkingDirectory; current != "" {
		return current
	}
	return s.Cwd
}

// DSH 0.2.2-rc.5 returns all visible summaries in activity order.
func (a *Adapter) summaries(ctx context.Context) ([]summary, *subagentParents, error) {
	var result struct {
		Items []summary `json:"items"`
	}
	if err := a.call(ctx, "session/list", struct{}{}, &result); err != nil {
		return nil, nil, err
	}
	if result.Items == nil {
		return nil, nil, errors.New("DSH returned no session list")
	}
	// Ordinary forks can also have a parent. Only DSH's explicit origin
	// distinguishes the child sessions that require a subagent address.
	parents := make(subagentParents)
	for _, item := range result.Items {
		if item.Origin == "subagent" {
			// An empty parent still identifies a child, but cannot address it.
			parents[item.ID] = item.ParentID
		}
	}
	a.parents.Store(&parents)
	return result.Items, &parents, nil
}

func (a *Adapter) ListSessions(ctx context.Context, cwd string, page session.PageOptions) (session.SessionPage, error) {
	if cwd != "" {
		absolute, err := filepath.Abs(cwd)
		if err != nil {
			return session.SessionPage{}, err
		}
		cwd = absolute
	}
	items, _, err := a.summaries(ctx)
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
		used := values.ModelSelection.LastUsed
		entry := session.Session{
			ID: item.ID, Agent: "dsh", Cwd: current, Title: title,
			RunStatus:         a.runStatus(item),
			ReadOnly:          item.Origin == "subagent",
			Blank:             item.Blank,
			RequiresMigration: item.FormatStatus == "migration-required",
			ModelProvider:     used.Provider,
			Model:             used.Model,
			ReasoningEffort:   used.ReasoningEffort,
			ModelSeq:          item.Projections.modelSeq(),
			UpdatedAt:         item.UpdatedAt / 1000,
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
