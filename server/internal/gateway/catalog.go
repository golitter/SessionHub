package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"

	"sessionhub/server/internal/registry"
)

type status struct {
	registry.Proxy
	Recovery  bool   `json:"recovery,omitempty"`
	Activity  bool   `json:"activity,omitempty"`
	Approvals bool   `json:"approvals,omitempty"`
	Online    bool   `json:"online"`
	Error     string `json:"error,omitempty"`
}

type position struct {
	ID     string `json:"id"`
	Agent  string `json:"agent"`
	Cursor string `json:"cursor,omitempty"`
	Retry  bool   `json:"retry,omitempty"`
}

type page struct {
	recovery   bool
	activity   bool
	approvals  bool
	rows       []object
	assistants []object
	next       string
}

type catalog struct {
	Proxies    []status `json:"proxies"`
	Sessions   []object `json:"sessions"`
	Next       *string  `json:"nextCursor"`
	assistants []object
}

func (g gateway) projects(w http.ResponseWriter, r *http.Request) {
	result := g.collect(r.Context(), "projects", nil, 0, "")
	writeJSON(w, 200, map[string]any{
		"recovery": true, "activity": true, "approvals": true, "projects": result.Sessions, "assistants": result.assistants, "proxies": result.Proxies,
	})
}

func (g gateway) sessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 25
	if s := q.Get("limit"); s != "" {
		n, err := strconv.ParseUint(s, 10, 31)
		if err != nil || n == 0 || n > 1000 {
			fail(w, 400, "invalid_limit", "limit must be between 1 and 1000")
			return
		}
		limit = int(n)
	}
	var positions []position
	if cursor := q.Get("cursor"); cursor != "" {
		if len(cursor) > 256<<10 || !decode(cursor, &positions) || len(positions) == 0 || !g.validPositions(positions) {
			fail(w, 400, "invalid_cursor", "invalid session list cursor")
			return
		}
	}
	writeJSON(w, 200, g.collect(r.Context(), "sessions", positions, limit, q.Get("cwd")))
}

type source struct{ id, agent string }

func (g gateway) validPositions(positions []position) bool {
	available := map[source]bool{}
	for _, p := range g.registry.List() {
		available[source{p.ID, p.Agent}] = true
	}
	for _, pos := range positions {
		key := source{pos.ID, pos.Agent}
		if !available[key] {
			return false
		}
		delete(available, key)
	}
	return true
}

// Split the page budget across online sources. Each contributes a complete
// native page, so its cursor never skips unseen rows. Unvisited sources go
// first on the next request, including when limit is smaller than the fleet.
func (g gateway) collect(ctx context.Context, kind string, positions []position, limit int, cwd string) catalog {
	ctx, cancel := context.WithTimeout(ctx, g.listTimeout)
	defer cancel()
	result := catalog{Proxies: []status{}, Sessions: []object{}, assistants: []object{}}
	indexes := map[source]int{}
	first := positions == nil
	for i, p := range g.registry.List() {
		online := g.hub.Online(p.ID, p.Agent)
		result.Proxies = append(result.Proxies, status{Proxy: p, Online: online})
		if online {
			indexes[source{p.ID, p.Agent}] = i
			if first {
				positions = append(positions, position{ID: p.ID, Agent: p.Agent})
			}
		}
	}
	pending := make([]position, 0, len(positions))
	for _, pos := range positions {
		if _, ok := indexes[source{pos.ID, pos.Agent}]; ok {
			pending = append(pending, pos)
		}
	}
	n := len(pending)
	if kind == "sessions" {
		n = min(n, limit)
	}
	pages := make([]page, n)
	var wg sync.WaitGroup
	for i, pos := range pending[:n] {
		p := &result.Proxies[indexes[source{pos.ID, pos.Agent}]]
		path := "/api/v1/" + kind
		if kind == "sessions" {
			quota := limit / n
			if i < limit%n {
				quota++
			}
			q := url.Values{"limit": {strconv.Itoa(quota)}}
			if cwd != "" {
				q.Set("cwd", cwd)
			}
			if pos.Cursor != "" {
				q.Set("cursor", pos.Cursor)
			}
			path += "?" + q.Encode()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, ok := g.fetch(ctx, p.Proxy, kind, path)
			if !ok || rows.next != "" && (rows.next == pos.Cursor || len(rows.next) > 2048) {
				p.Online = g.hub.Online(p.ID, p.Agent)
				p.Error = "代理读取失败，请刷新重试"
				if ctx.Err() == context.DeadlineExceeded {
					p.Error = "代理读取超时"
				}
				return
			}
			p.Recovery = rows.recovery
			p.Activity = rows.activity
			p.Approvals = rows.approvals
			pages[i] = rows
		}()
	}
	wg.Wait()
	next := pending[n:]
	for i, page := range pages {
		result.Sessions = append(result.Sessions, page.rows...)
		result.assistants = append(result.assistants, page.assistants...)
		pos := pending[i]
		p := result.Proxies[indexes[source{pos.ID, pos.Agent}]]
		switch {
		case page.next != "":
			pos.Cursor, pos.Retry = page.next, false
		case !first && p.Online && p.Error != "" && !pos.Retry:
			// A failed source may recover on the next page. Carry this
			// position once, without trapping restore in a cursor loop.
			pos.Retry = true
		default:
			continue
		}
		next = append(next, pos)
	}
	if kind == "sessions" {
		sort.SliceStable(result.Sessions, func(i, j int) bool {
			return updated(result.Sessions[i]) > updated(result.Sessions[j])
		})
		if len(next) > 0 {
			cursor := encode(next)
			result.Next = &cursor
		}
	}
	return result
}

func updated(o object) int64 {
	var value int64
	_ = json.Unmarshal(o["updatedAt"], &value)
	return value
}

func (g gateway) fetch(ctx context.Context, p registry.Proxy, kind, path string) (page, bool) {
	resp, err := g.hub.Do(ctx, p.ID, p.Agent, "GET", path, nil)
	if err != nil {
		return page{}, false
	}
	defer resp.Body.Close()
	var data struct {
		Recovery   bool     `json:"recovery"`
		Activity   bool     `json:"activity"`
		Approvals  bool     `json:"approvals"`
		Sessions   []object `json:"sessions"`
		Projects   []object `json:"projects"`
		Assistants []object `json:"assistants"`
		Next       string   `json:"nextCursor"`
	}
	if resp.StatusCode != 200 || !readJSON(resp.Body, 8<<20, &data) {
		return page{}, false
	}
	out := page{rows: data.Sessions, next: data.Next}
	if kind == "projects" {
		out = page{recovery: data.Recovery, activity: data.Activity, approvals: data.Approvals, rows: data.Projects, assistants: data.Assistants}
		// Each local proxy serves one assistant. Older proxies can still
		// contribute projects without advertising independent creation.
		if len(out.assistants) > 1 {
			return page{}, false
		}
		for _, assistant := range out.assistants {
			if assistant.text("id") != "independent" || string(assistant["independent"]) != "true" ||
				!qualifyRow(assistant, p, "projects") {
				return page{}, false
			}
		}
	}
	if out.rows == nil {
		return page{}, false
	}
	for _, o := range out.rows {
		if !qualifyRow(o, p, kind) {
			return page{}, false
		}
		// A history row identifies a session to resume and, independently,
		// an optional directory in which the same agent can start a new one.
		if _, ok := o["historyProjectId"]; ok {
			project := o.text("historyProjectId")
			if kind != "sessions" || !usable(project) || project == "independent" || string(o["independent"]) == "true" {
				return page{}, false
			}
			o.put("historyProjectId", qualified(p, "projects", project))
		}
	}
	return out, true
}

func qualifyRow(o object, p registry.Proxy, kind string) bool {
	native := o.text("id")
	if o.text("agent") != p.Agent || !usable(native) {
		return false
	}
	o.put("id", qualified(p, kind, native))
	o.source(p, native)
	return true
}
