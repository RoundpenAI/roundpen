package agentapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

func (h *Handler) mountBrowser(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/me/environments/browser/agent-session", h.activeBrowserSession)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/browser", h.browserStatus)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/browser/screenshot", h.browserScreenshot)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/browser/takeover", h.browserTakeover)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/browser/input", h.browserInput)
}

func (h *Handler) loadOwnedSession(w http.ResponseWriter, r *http.Request) (*agentsession.Session, bool) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	id := r.PathValue("id")
	sess, err := h.Store.Get(r.Context(), id)
	if errors.Is(err, agentsession.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, "not found")
		return nil, false
	}
	if err != nil {
		httpx.WriteErrOrInternal(w, r, err, nil)
		return nil, false
	}
	if sess.UserID != user.Username && user.Role != "admin" {
		httpx.WriteErr(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return sess, true
}

// hubKey resolves the browser Hub id without starting the Browser VM.
// Status polls must stay cheap; use ensureHubKey when CDP work is needed.
func (h *Handler) hubKey(r *http.Request, sess *agentsession.Session) string {
	if h.Envs != nil && sess != nil {
		userID := sess.UserID
		if user := auth.GetUser(r.Context()); user != nil {
			userID = user.Username
		}
		// Ask the provider first: a stale sandbox mapping must not shadow the
		// key EnsureBrowser hands out for external providers.
		if h.Envs.BrowserSourceFor(userID).EffectiveProvider() != config.CDPProviderDocker {
			return userenv.BrowserKey(userID)
		}
		if id, err := h.Envs.BrowserSandboxID(r.Context(), userID); err == nil && id != "" {
			return id
		}
	}
	return browser.AgentBrowserID(sess.ID)
}

// ensureHubKey starts/resumes the user's Browser environment when present,
// then returns the Hub id used for CDP.
func (h *Handler) ensureHubKey(r *http.Request, sess *agentsession.Session) string {
	if h.Envs != nil && sess != nil {
		userID := sess.UserID
		if user := auth.GetUser(r.Context()); user != nil {
			userID = user.Username
		}
		if target, err := h.Envs.EnsureBrowser(r.Context(), userID); err == nil && target != nil {
			if h.Hub != nil {
				src := h.Envs.BrowserSourceFor(userID)
				profile, err := browser.EnsureProfile(h.Hub.ProfileRoot(), userID)
				if err != nil {
					h.Hub.SetSource(target.Key, src)
				} else {
					h.Hub.Bind(target.Key, src, profile)
				}
			}
			return target.Key
		}
		// EnsureBrowser failed: only the docker provider has a managed container
		// to fall back to. External providers keep their stable user key.
		if h.Envs.BrowserSourceFor(userID).EffectiveProvider() != config.CDPProviderDocker {
			return userenv.BrowserKey(userID)
		}
		if id, err := h.Envs.BrowserSandboxID(r.Context(), userID); err == nil && id != "" {
			return id
		}
	}
	return browser.AgentBrowserID(sess.ID)
}

// The standalone browser page uses the same session panel as chat. Opening
// the provider's debugger can create an unrelated browser session.
func (h *Handler) activeBrowserSession(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var id string
	if h.Hub != nil && h.Envs != nil {
		key := h.hubKey(r, &agentsession.Session{UserID: user.Username})
		id = h.Hub.AgentSessionID(key)
		if id != "" {
			s, err := h.Store.Get(r.Context(), id)
			if err != nil || s.UserID != user.Username {
				id = ""
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"sessionId": id})
}

type browserResponse struct {
	browser.AgentPageStatus
	SessionID string `json:"sessionId"`
	HubID     string `json:"hubId"`
	OK        bool   `json:"ok"`
}

func (h *Handler) browserStatus(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	key := h.hubKey(r, sess)
	httpx.WriteJSON(w, http.StatusOK, browserResponse{h.Hub.AgentStatus(key, sess.ID), sess.ID, key, true})
}

func (h *Handler) browserScreenshot(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	engine, err := h.Hub.AgentEngine(h.hubKey(r, sess), sess.ID, r.URL.Query().Get("pageId"), false)
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, err.Error())
		return
	}
	png, err := engine.Screenshot(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

type takeoverReq struct {
	PageID  string `json:"pageId"`
	Reopen  bool   `json:"reopen"`
	Enabled bool   `json:"enabled"`
}

func (h *Handler) browserTakeover(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	var req takeoverReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	key := h.hubKey(r, sess)
	if req.Enabled && req.Reopen {
		st := h.Hub.AgentStatus(key, sess.ID)
		if st.PageID != req.PageID || st.ReopenURL == "" || h.ensureHubKey(r, sess) != key {
			httpx.WriteErr(w, http.StatusConflict, browser.ErrPageChanged.Error())
			return
		}
	}
	st, err := h.Hub.SetAgentTakeover(r.Context(), key, sess.ID, req.PageID, req.Enabled, req.Reopen)
	if errors.Is(err, browser.ErrPageChanged) {
		httpx.WriteErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, "无法重新打开上次页面，请重试或让助手重新访问目标网址")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, browserResponse{st, sess.ID, key, true})
}

type browserInputReq struct {
	PageID string  `json:"pageId"`
	Type   string  `json:"type"` // click | move | wheel | type | key
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	DeltaX float64 `json:"deltaX"`
	DeltaY float64 `json:"deltaY"`
	Text   string  `json:"text"`
	Key    string  `json:"key"`
}

func (h *Handler) browserInput(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	var req browserInputReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	engine, err := h.Hub.AgentEngine(h.hubKey(r, sess), sess.ID, req.PageID, true)
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, err.Error())
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Type)) {
	case "click":
		err = engine.InputClick(r.Context(), req.X, req.Y)
	case "move":
		err = engine.InputMove(r.Context(), req.X, req.Y)
	case "wheel":
		err = engine.InputWheel(r.Context(), req.X, req.Y, req.DeltaX, req.DeltaY)
	case "type":
		if req.Text == "" {
			httpx.WriteErr(w, http.StatusBadRequest, "text is required")
			return
		}
		err = engine.InputType(r.Context(), req.Text)
	case "key":
		if strings.TrimSpace(req.Key) == "" {
			httpx.WriteErr(w, http.StatusBadRequest, "key is required")
			return
		}
		err = engine.InputKey(r.Context(), req.Key)
	default:
		httpx.WriteErr(w, http.StatusBadRequest, "type must be click|move|wheel|type|key")
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "url": engine.URL()})
}
