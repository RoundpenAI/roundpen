// Package agentapi serves Agent Web UI REST + WebSocket endpoints.
package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/agentenv"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/browsetask"
	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/rungit"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
}

// Handler serves /v1/agents and /v1/agent-sessions.
type Handler struct {
	RunGit             *rungit.Service
	ValidateConnection func(*http.Request) bool
	streams            sync.Map // *manager.Runtime -> *liveSession
	Assistants         *assistant.Store
	Log                *slog.Logger
	Store              *agentsession.Store
	ACP                *manager.Manager
	Provisioner        *agentenv.Provisioner
	Sandboxes          sandbox.Manager
	LLMGW              *llmgw.Gateway
	Hub                *browser.Hub
	Tasks              *browsetask.Store
	Tickets            *assistticket.Store
	DestroySbx         bool // delete sandbox on session delete
}

// Mount registers routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/agents", h.listAgents)
	mux.HandleFunc("GET /v1/agent-sessions", h.listSessions)
	mux.HandleFunc("POST /v1/agent-sessions", h.createSession)
	mux.HandleFunc("GET /v1/agent-sessions/{id}", h.getSession)
	mux.HandleFunc("DELETE /v1/agent-sessions/{id}", h.deleteSession)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/messages", h.listMessages)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/ws", h.sessionWS)
	h.mountRuns(mux)
	h.mountBrowser(mux)
	h.mountTasks(mux)
}

func (h *Handler) listAgents(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"agents": h.ACP.Providers()})
}

func (h *Handler) listSessions(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	list, err := h.Store.ListByUser(r.Context(), user.Username, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []*agentsession.Session{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

type createReq struct {
	Title       string `json:"title"`
	ProviderID  string `json:"providerId"`
	AssistantID string `json:"assistantId"`
}

func (h *Handler) createSession(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req createReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.ProviderID == "" {
		req.ProviderID = "sysadmin"
	}
	if req.Title == "" {
		req.Title = "New chat"
	}

	sess, err := h.startSession(r.Context(), user, req.Title, req.ProviderID, req.AssistantID)
	if err != nil {
		writeSessionStartErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

type sessionStartError struct {
	Code int
	Msg  string
}

func (e *sessionStartError) Error() string { return e.Msg }

func writeSessionStartErr(w http.ResponseWriter, err error) {
	var se *sessionStartError
	if errors.As(err, &se) {
		writeErr(w, se.Code, se.Msg)
		return
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

// DefaultAssistantProvider is the ACP provider used for new assistant chats.
// The system assistant runs in-process and connects to browser tools on demand.
const DefaultAssistantProvider = "sysadmin"

// StartForAssistant creates or is used by assistants ensure-session.
func (h *Handler) StartForAssistant(ctx context.Context, user *storage.User, assistantID, title string) (*agentsession.Session, error) {
	if title == "" {
		title = "Chat"
	}
	return h.startSession(ctx, user, title, DefaultAssistantProvider, assistantID)
}

func (h *Handler) startSession(ctx context.Context, user *storage.User, title, providerID, assistantID string) (*agentsession.Session, error) {
	provMeta, ok := providers.ByID(h.ACP.Providers(), providerID)
	if !ok || !provMeta.Enabled {
		return nil, &sessionStartError{Code: http.StatusBadRequest, Msg: "unknown provider"}
	}

	a, err := h.Assistants.ExecutionAssistant(ctx, user.Username, assistantID)
	if err != nil {
		return nil, &sessionStartError{Code: http.StatusForbidden, Msg: err.Error()}
	}
	sess, err := h.Store.Create(ctx, user.Username, title, providerID, "", a.ID)
	if err != nil {
		return nil, err
	}

	sandboxID := ""
	if providers.NeedsSandbox(provMeta) {
		prov := *h.Provisioner
		if provMeta.TemplateID != "" {
			prov.Config.TemplateID = provMeta.TemplateID
		}
		if h.LLMGW != nil {
			prov.Config.DefaultModel = h.LLMGW.DefaultModel()
		}
		res, err := prov.Provision(ctx, sess.ID, providerID, user.Username)
		if err != nil {
			_ = h.Store.Delete(ctx, sess.ID)
			return nil, &sessionStartError{Code: http.StatusBadGateway, Msg: "provision sandbox: " + err.Error()}
		}
		_ = h.Store.UpdateSandbox(ctx, sess.ID, res.Sandbox.ID)
		sess.SandboxID = res.Sandbox.ID
		sandboxID = res.Sandbox.ID
	}

	actor := manager.Actor{
		Username: user.Username,
		Role:     string(user.Role),
		APIKey:   user.APIKey,
	}
	if _, err := h.ACP.Start(ctx, sess.ID, sandboxID, providerID, manager.StartOpts{
		Actor: actor,
	}); err != nil {
		if sandboxID != "" {
			_ = h.Sandboxes.Delete(ctx, sandboxID)
		}
		_ = h.Store.Delete(ctx, sess.ID)
		return nil, &sessionStartError{Code: http.StatusBadGateway, Msg: "start agent: " + err.Error()}
	}
	return sess, nil
}

func (h *Handler) getSession(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sess, err := h.Store.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, agentsession.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sess.UserID != user.Username && user.Role != "admin" {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (h *Handler) deleteSession(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := r.PathValue("id")
	sess, err := h.Store.Get(r.Context(), id)
	if errors.Is(err, agentsession.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sess.UserID != user.Username && user.Role != "admin" {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if h.ACP != nil {
		h.ACP.Stop(id)
	}
	if err := h.Store.Delete(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.DestroySbx && sess.SandboxID != "" && h.Sandboxes != nil {
		_ = h.Sandboxes.Delete(r.Context(), sess.SandboxID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listMessages(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sess, err := h.Store.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, agentsession.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil || (sess.UserID != user.Username && user.Role != "admin") {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	msgs, err := h.Store.ListMessages(r.Context(), sess.ID, 2000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if msgs == nil {
		msgs = []*agentsession.Message{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

type wsIn struct {
	Repository string `json:"repository,omitempty"`
	RetryOf    string `json:"retryOf,omitempty"`
	Type       string `json:"type"`
	Text       string `json:"text,omitempty"`
	OptionID   string `json:"optionId,omitempty"`
	RequestID  string `json:"requestId,omitempty"`
	Enabled    bool   `json:"enabled"`
}

type wsOut struct {
	Rejected   bool   `json:"rejected,omitempty"`
	RunID      string `json:"runId,omitempty"`
	RunStatus  string `json:"runStatus,omitempty"`
	Type       string `json:"type"`
	Event      any    `json:"event,omitempty"`
	Message    string `json:"message,omitempty"`
	StopReason string `json:"stopReason,omitempty"`
	RequestID  string `json:"requestId,omitempty"`
	Title      string `json:"title,omitempty"`
	Options    any    `json:"options,omitempty"`
	TicketID   string `json:"ticketId,omitempty"`
}

func (h *Handler) sessionWS(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := r.PathValue("id")
	sess, err := h.Store.Get(r.Context(), id)
	if errors.Is(err, agentsession.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil || sess.UserID != user.Username || sess.Status != "active" {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	a, err := h.Assistants.ExecutionAssistant(r.Context(), sess.UserID, sess.AssistantID)
	if err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	sess.AssistantID = a.ID
	rt, ok := h.ACP.Get(id)
	needsStart := !ok
	if needsStart {
		provMeta, found := providers.ByID(h.ACP.Providers(), sess.ProviderID)
		if !found || !provMeta.Enabled {
			writeErr(w, http.StatusConflict, "unknown provider")
			return
		}
		if providers.NeedsSandbox(provMeta) && sess.SandboxID == "" {
			writeErr(w, http.StatusConflict, "agent runtime not running")
			return
		}
	}

	// Upgrade before Start so the browser leaves CONNECTING quickly.
	// A slow/hanging ACP Start used to block the handshake entirely.
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	var writeMu sync.Mutex
	write := func(v any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_ = conn.WriteJSON(v)
	}

	// Push a frame immediately so reverse proxies flush the 101 upgrade
	// before ACP Start (which can take seconds) runs on this goroutine.
	write(wsOut{Type: "hello", Message: "ok"})

	if needsStart {
		actor := manager.Actor{
			Username: user.Username,
			Role:     string(user.Role),
			APIKey:   user.APIKey,
		}
		// Detach from the HTTP request context: the browser already has an
		// open socket; canceling Start when the request ctx flaps (proxy /
		// Strict Mode reconnect) leaves the UI stuck on 「连接中」.
		var startErr error
		rt, startErr = h.ACP.Start(context.Background(), sess.ID, sess.SandboxID, sess.ProviderID, manager.StartOpts{Actor: actor})
		if startErr != nil {
			// Concurrent WS may have started the runtime between Get and Start.
			if existing, ok := h.ACP.Get(id); ok {
				rt = existing
			} else {
				write(wsOut{Type: "error", Message: "restart agent: " + startErr.Error()})
				return
			}
		}
	}
	if rt == nil {
		write(wsOut{Type: "error", Message: "agent runtime not available"})
		return
	}

	const (
		wsPongWait  = 60 * time.Second
		wsPingEvery = 30 * time.Second
	)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		t := time.NewTicker(wsPingEvery)
		defer t.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-t.C:
				writeMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := conn.WriteMessage(websocket.PingMessage, nil)
				writeMu.Unlock()
				if err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	live := h.stream(rt, sess)
	unsubscribe := live.subscribe(write)
	defer unsubscribe()
	// Explicit opt-in only for prompts submitted from this connection.
	auto := false
	source, disconnect := context.WithCancel(r.Context())
	defer disconnect()
	for {
		var in wsIn
		if err := conn.ReadJSON(&in); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		if h.ValidateConnection != nil && !h.ValidateConnection(r) {
			write(wsOut{Type: "error", Message: "login expired"})
			return
		}
		switch strings.ToLower(in.Type) {
		case "prompt":
			in.Text = strings.TrimSpace(in.Text)
			if in.Text == "" && in.RetryOf == "" {
				continue
			}
			if err := live.start(source, in, auto); err != nil {
				write(wsOut{Type: "error", Rejected: true, Message: err.Error()})
			}
		case "cancel":
			live.cancelTurn()
			_ = h.ACP.Cancel(r.Context(), sess.ID)
		case "auto":
			auto = in.Enabled
		case "permission":
			// Compatibility for old clients. REST and WS commit the same ticket.
			if err := live.decide(r.Context(), in.RequestID, in.OptionID); err != nil {
				write(wsOut{Type: "error", Message: err.Error()})
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"message": msg})
}
