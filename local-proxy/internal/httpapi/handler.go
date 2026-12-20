package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const responseWriteTimeout = 15 * time.Second

type api struct {
	running    map[string]time.Time
	approvals  map[string]*pendingApproval
	outputs    outputStore
	images     imageStore
	adapter    session.Adapter
	projects   []Project
	workspaces *workspaces
	mu         sync.Mutex
	active     map[string]bool
	stops      map[string]*stopGrant
	offers     map[string]queueOffer
}

func NewHandler(adapter session.Adapter, token string) http.Handler {
	return NewHandlerWithMailLogin(adapter, token, nil)
}

func NewHandlerWithMailLogin(adapter session.Adapter, token string, login *MailLogin, projects ...Project) http.Handler {
	return WithAuthentication(NewRoutes(adapter, projects...), token, login)
}

// NewRoutes provides only the business API for authenticated transports.
// Wrap it with WithAuthentication before serving it on a local listener.
func NewRoutes(adapter session.Adapter, projects ...Project) http.Handler {
	api := &api{
		running:   make(map[string]time.Time),
		approvals: make(map[string]*pendingApproval),
		adapter:   adapter, projects: append([]Project{}, projects...),
		active: make(map[string]bool), offers: make(map[string]queueOffer),
		stops: make(map[string]*stopGrant),
	}
	api.workspaces = newWorkspaces(adapter, api.projects)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/projects/{id}/images", api.upload("projects"))
	mux.HandleFunc("POST /api/v1/sessions/{id}/images", api.upload("sessions"))
	mux.HandleFunc("GET /api/v1/projects", api.listProjects)
	mux.HandleFunc("POST /api/v1/projects/{id}/sessions", api.start)
	mux.HandleFunc("GET /api/v1/sessions", api.list)
	mux.HandleFunc("GET /api/v1/sessions/{id}/history", api.history)
	mux.HandleFunc("GET /api/v1/sessions/{id}/files", api.output)
	mux.HandleFunc("POST /api/v1/sessions/{id}/messages", api.send)
	mux.HandleFunc("POST /api/v1/sessions/{id}/queue", api.enqueue)
	mux.HandleFunc("POST /api/v1/sessions/{id}/approval", api.approve)
	mux.HandleFunc("POST /api/v1/sessions/{id}/stop", api.stop)
	return mux
}

func WithAuthentication(routes http.Handler, token string, login *MailLogin) http.Handler {
	authorization := []byte("Bearer " + token)
	browsers := newBrowserSessions(login)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		auth := r.Header.Get("Authorization")
		master := token != "" && subtle.ConstantTimeCompare([]byte(auth), authorization) == 1
		if token != "" && r.URL.Path == "/api/v1/browser-session" {
			browsers.handle(w, r, master)
			return
		}
		if login != nil && !login.Persistent() && token != "" && r.URL.Path == "/api/v1/mail-login" {
			login.handle(w, r, auth)
			return
		}
		if token == "" || !(master || login.valid(auth) || (auth == "" && browsers.valid(r))) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "a SessionHub bearer token is required")
			return
		}
		routes.ServeHTTP(w, r)
	})
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page, err := pageOptions(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.adapter.ListSessions(r.Context(), query.Get("cwd"), page)
	if err == nil && a.workspaces != nil {
		result.Sessions = a.workspaces.decorate(result.Sessions)
		a.mu.Lock()
		for i, row := range result.Sessions {
			if a.approvals[row.ID] != nil {
				result.Sessions[i].RunStatus = "approval"
			} else if (a.stops[row.ID] != nil || !a.running[row.ID].IsZero()) && row.RunStatus != "waiting" && row.RunStatus != "approval" {
				result.Sessions[i].RunStatus = "running"
			}
		}
		a.mu.Unlock()
		if query.Get("cwd") == "" {
			a.outputs.observe(result.Sessions)
		}
	}
	writeResult(w, result, err)
}

func (a *api) history(w http.ResponseWriter, r *http.Request) {
	page, err := pageOptions(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sessionID := r.PathValue("id")
	if strings.TrimSpace(sessionID) == "" {
		writeError(w, http.StatusBadRequest, "the session ID is required")
		return
	}
	query := r.URL.Query()
	view := query.Get("view")
	images := query.Get("images") == "only"
	if view != "" && (view != "messages" || images) {
		writeError(w, http.StatusBadRequest, "unsupported history view")
		return
	}
	page.IncludeActivity = view == "messages"
	page.OmitImages = view == "messages"
	page.IncludeModel = !images && page.Cursor == "" && (view == "" || query.Get("model") == "1")
	// A native snapshot taken before writeback may return after cleanup.
	// Keep the send lock in the UI until a read starts after completion.
	track := view == "messages" && page.Cursor == ""
	var start time.Time
	if track {
		a.mu.Lock()
		start = a.running[sessionID]
		a.mu.Unlock()
	}
	result, err := a.adapter.ReadSessionHistory(r.Context(), sessionID, page)
	if errors.Is(err, session.ErrSubagentUnavailable) {
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"code": "subagent_unavailable", "error": session.ErrSubagentUnavailable.Error(),
		})
		return
	}
	if err == nil && (view == "messages" || images) {
		var outputs *outputListing
		if !images && result.SessionID == sessionID && (a.workspaces != nil || len(a.projects) > 0) {
			outputs = &outputListing{api: a, ctx: r.Context(), id: sessionID, page: page}
			defer outputs.close()
		}
		result, err = messageView(result, images, outputs)
		if track && result.SessionID == sessionID {
			a.mu.Lock()
			if current := a.running[sessionID]; !current.IsZero() {
				start = current
			}
			a.mu.Unlock()
			if !start.IsZero() {
				elapsed := time.Since(start).Milliseconds()
				result.RunningForMS = &elapsed
			}
		}
	}
	writeResult(w, result, err)
}

type messageInput struct {
	recovery  bool
	activity  bool
	approvals bool
	images    []session.Image
	sessionID string
	text      string
	requestID *string
}

func jsonContent(r *http.Request) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mediaType == "application/json"
}

func (a *api) readMessage(w http.ResponseWriter, r *http.Request, kind string) *messageInput {
	if !jsonContent(r) {
		writeError(w, http.StatusUnsupportedMediaType, "use Content-Type: application/json")
		return nil
	}
	sessionID := r.PathValue("id")
	if strings.TrimSpace(sessionID) == "" {
		writeError(w, http.StatusBadRequest, "the session ID is required")
		return nil
	}
	var body struct {
		Recovery  bool            `json:"recovery"`
		Activity  bool            `json:"activity"`
		Approvals bool            `json:"approvals"`
		ImageIDs  []string        `json:"imageIds"`
		Text      string          `json:"text"`
		RequestID json.RawMessage `json:"requestId"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "provide a JSON object with message text")
		return nil
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF || (strings.TrimSpace(body.Text) == "" && len(body.ImageIDs) == 0) {
		writeError(w, http.StatusBadRequest, "provide one JSON object with non-empty message text")
		return nil
	}
	if kind == "queue" && (body.Activity || body.Recovery) {
		writeError(w, 400, "queued messages cannot stream activity")
		return nil
	}
	if kind == "queue" && body.Approvals {
		writeError(w, 400, "queued messages cannot handle approvals")
		return nil
	}
	var requestID *string
	if body.RequestID != nil {
		if err := json.Unmarshal(body.RequestID, &requestID); err != nil || requestID == nil {
			writeError(w, http.StatusBadRequest, "requestId must be a string")
			return nil
		}
	}
	var images []session.Image
	if len(body.ImageIDs) > 0 {
		if kind == "queue" {
			writeError(w, 400, "images cannot be queued")
			return nil
		}
		var err error
		images, err = a.images.take(kind+"/"+sessionID, body.ImageIDs)
		if err != nil || session.ValidateImages(images) != nil {
			writeError(w, 400, "图片已过期、格式不支持或超过大小限制，请重新选择。")
			return nil
		}
		if strings.TrimSpace(body.Text) == "" {
			body.Text = "请查看图片。"
		}
	}
	return &messageInput{recovery: body.Recovery, activity: body.Activity, approvals: body.Approvals, images: images, sessionID: sessionID, text: body.Text, requestID: requestID}
}

func (a *api) send(w http.ResponseWriter, r *http.Request) {
	input := a.readMessage(w, r, "sessions")
	if input == nil {
		return
	}
	id, requestID := input.sessionID, input.requestID
	reserved := a.reserve(input, false)
	reader, canReplay := a.adapter.(session.CompletedReplayer)
	if reserved {
		defer a.release(id)
	} else if !canReplay || requestID == nil {
		writeError(w, http.StatusConflict, "SessionHub is already sending a message to this session")
		return
	}
	err := a.streamTurn(w, r, id, input.approvals && reserved, input.activity && reserved, input.recovery && reserved, func(ctx context.Context, emit func(session.Event) error) error {
		ctx = session.WithImages(ctx, input.images)
		if !reserved {
			return reader.ReplaySessionMessage(ctx, id, input.text, *requestID, emit)
		}
		return session.Send(ctx, a.adapter, id, input.text, requestID, emit)
	})
	if errors.Is(err, session.ErrActiveWriter) && len(input.images) == 0 {
		a.offerQueue(w, input, err)
	} else if err != nil {
		writeResult(w, nil, err)
	}
}

// Only pre-stream errors can still change the HTTP status. Once a native
// session ID is known, failures belong to that session's event stream.
func (a *api) streamTurn(w http.ResponseWriter, r *http.Request, sessionID string, approvals, activity, recovery bool, send turnSender) error {
	var grant *stopGrant
	defer func() { a.retireStop(sessionID, grant) }()
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	var streaming, terminal bool
	var acceptedID string
	var owner approvalOwner
	var writeErr error
	emit := func(event session.Event) error {
		if event.Type == "turn.activity" && (!activity || terminal || !owner.matches(event) || event.Activity == nil || !validActivity(*event.Activity)) {
			return nil
		}
		if activity && event.Type == "codex.event" && !compactEvent(&event) {
			return nil
		}
		if event.Terminal && grant != nil {
			// Revoke immediately. Waiting for an in-flight interrupt must
			// happen after the native event reader has returned.
			a.mu.Lock()
			delete(a.stops, sessionID)
			a.mu.Unlock()
		}
		if err := r.Context().Err(); err != nil {
			return err
		}
		deadlineErr := controller.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
		if deadlineErr != nil && !errors.Is(deadlineErr, http.ErrNotSupported) {
			writeErr = deadlineErr
			return writeErr
		}
		if !streaming {
			w.Header().Set("Content-Type", "application/x-ndjson")
			streaming = true
			if sessionID == "" {
				sessionID = event.SessionID
			}
		}
		if event.RequestID != "" {
			acceptedID = event.RequestID
		}
		if event.Type == "turn.accepted" && event.SessionID == sessionID && owner.sessionID == "" {
			owner = approvalIdentity(event)
			grant = a.grantStop(&event)
		}
		event.Cwd = workspaceCwd(event.Cwd)
		if writeErr = encoder.Encode(event); writeErr != nil {
			return writeErr
		}
		// Send progress immediately, but let net/http flush the terminal
		// event with the end of the response after CLI cleanup.
		if event.Terminal {
			terminal = true
			return nil
		}
		if writeErr = controller.Flush(); writeErr != nil {
			return writeErr
		}
		if deadlineErr == nil {
			writeErr = controller.SetWriteDeadline(time.Time{})
		}
		return writeErr
	}
	ctx := r.Context()
	if activity {
		ctx = session.WithActivity(ctx)
	}
	var err error
	if recovery {
		err = a.followTurn(ctx, sessionID, approvals, send, emit, 15*time.Second)
	} else {
		if approvals {
			ctx = session.WithApprovalHandler(ctx, func(promptCtx context.Context, event session.Event, info session.Approval) string {
				if terminal || writeErr != nil || !owner.matches(event) {
					return "decline"
				}
				return a.requestApproval(promptCtx, owner, info, emit)
			})
		}
		err = send(ctx, emit)
	}
	if err == nil || terminal || writeErr != nil || r.Context().Err() != nil {
		return nil
	}
	if !streaming {
		return err
	}
	_ = emit(session.Event{Type: "turn.error", SessionID: sessionID, RequestID: acceptedID, Message: err.Error(), Terminal: true})
	return nil
}

func (a *api) reserve(input *messageInput, confirmQueue bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running[input.sessionID].IsZero() || a.active[input.sessionID] || (confirmQueue && !a.offers[input.sessionID].matches(input)) {
		return false
	}
	// A fresh send supersedes an older offer. Consume a confirmation before
	// contacting Codex, even if the client later loses the receipt.
	delete(a.offers, input.sessionID)
	a.active[input.sessionID] = true
	return true
}

func (a *api) release(sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.active, sessionID)
}

func pageOptions(query url.Values) (session.PageOptions, error) {
	limit := session.DefaultPageSize
	if value := query.Get("limit"); value != "" {
		number, err := strconv.ParseUint(value, 10, 31)
		if err != nil || number == 0 {
			return session.PageOptions{}, errors.New("limit must be a positive integer")
		}
		limit = int(number)
	}
	return session.PageOptions{Limit: limit, Cursor: query.Get("cursor")}, nil
}

func errorStatus(err error) int {
	switch {
	case errors.Is(err, session.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, session.ErrBusy):
		return http.StatusConflict
	case errors.Is(err, session.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

func writeResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		writeError(w, errorStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(responseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
