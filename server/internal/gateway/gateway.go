// Package gateway implements the browser API over registered local proxies.
package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	localproxy "sessionhub/local-proxy"
	"sessionhub/server/internal/registry"
)

type directory interface {
	List() []registry.Proxy
	Authorized(id, agent, authorization string) bool
}

type transport interface {
	Online(id, agent string) bool
	Connect(http.ResponseWriter, *http.Request, string, string)
	Do(context.Context, string, string, string, string, []byte) (*http.Response, error)
}

type gateway struct {
	registry    directory
	hub         transport
	listTimeout time.Duration
}

func New(token string, records directory, hub transport) http.Handler {
	return NewWithMailLogin(token, records, hub, nil)
}

func NewWithMailLogin(token string, records directory, hub transport, login *localproxy.MailLogin) http.Handler {
	// Keep partial results inside the browser background refresh budget.
	g := gateway{registry: records, hub: hub, listTimeout: 5 * time.Second}
	api := http.NewServeMux()
	api.HandleFunc("POST /api/v1/projects/{id}/images", g.route("projects", "images"))
	api.HandleFunc("POST /api/v1/sessions/{id}/images", g.route("sessions", "images"))
	api.HandleFunc("GET /api/v1/projects", g.projects)
	api.HandleFunc("GET /api/v1/sessions", g.sessions)
	api.HandleFunc("GET /api/v1/sessions/{id}/files", g.route("sessions", "files"))
	api.HandleFunc("GET /api/v1/sessions/{id}/history", g.route("sessions", "history"))
	api.HandleFunc("POST /api/v1/projects/{id}/sessions", g.route("projects", "sessions"))
	api.HandleFunc("POST /api/v1/sessions/{id}/messages", g.route("sessions", "messages"))
	api.HandleFunc("POST /api/v1/sessions/{id}/queue", g.route("sessions", "queue"))
	api.HandleFunc("POST /api/v1/sessions/{id}/approval", g.route("sessions", "approval"))
	api.HandleFunc("POST /api/v1/sessions/{id}/stop", g.route("sessions", "stop"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/connect/{proxy}/{agent}", func(w http.ResponseWriter, r *http.Request) {
		id, agent := r.PathValue("proxy"), r.PathValue("agent")
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || !records.Authorized(id, agent, r.Header.Get("Authorization")) {
			fail(w, 401, "unauthorized", "proxy authentication required")
			return
		}
		hub.Connect(w, r, id, agent)
	})
	protected := localproxy.WithMailLogin(token, api, login)
	mux.HandleFunc("/api/v1/browser-session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-SessionHub-Mode", "unified")
		if login.Persistent() {
			w.Header().Set("X-SessionHub-Mail-Login", "persistent")
		} else if login != nil {
			w.Header().Set("X-SessionHub-Mail-Login", "enabled")
		}
		protected.ServeHTTP(w, r)
	})
	mux.Handle("/", protected)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "error": message})
}

// Preserve native fields, including large integer sequence numbers.
type object map[string]json.RawMessage

func (o object) text(key string) string {
	var value string
	_ = json.Unmarshal(o[key], &value)
	return value
}

func (o object) put(key, value string) { o[key], _ = json.Marshal(value) }

func (o object) source(p registry.Proxy, native string) {
	o.put("proxyId", p.ID)
	o.put("proxyName", p.Name)
	o.put("nativeId", native)
}

// Namespace projects and sessions separately. No server-side lookup table or
// list position is needed to route a bookmark after the next restart.
func encode(v any) string {
	data, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decode(s string, v any) bool {
	data, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(data, v) == nil && encode(v) == s
}

func qualified(p registry.Proxy, kind, native string) string {
	return encode([4]string{p.ID, p.Agent, kind, native})
}

func usable(native string) bool {
	return strings.TrimSpace(native) != "" && native != "." && native != ".." && len(native) <= 8192
}

func (g gateway) resolve(id, kind string) (registry.Proxy, string, bool) {
	var parts [4]string
	if len(id) <= 65536 && decode(id, &parts) && parts[2] == kind && usable(parts[3]) {
		for _, p := range g.registry.List() {
			if p.ID == parts[0] && p.Agent == parts[1] {
				return p, parts[3], true
			}
		}
	}
	return registry.Proxy{}, "", false
}

// Read through EOF so an interrupted response cannot be treated as complete.
func readJSON(r io.Reader, max int64, dst any) bool {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	return err == nil && int64(len(data)) <= max && json.Unmarshal(data, dst) == nil
}
