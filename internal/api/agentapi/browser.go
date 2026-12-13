package agentapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/policy"
)

func (h *Handler) mountBrowser(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/agent-sessions/{id}/browser", h.browserStatus)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/browser/screenshot", h.browserScreenshot)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/browser/takeover", h.browserTakeover)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/browser/input", h.browserInput)
}

func (h *Handler) loadOwnedSession(w http.ResponseWriter, r *http.Request) (*agentsession.Session, bool) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	id := r.PathValue("id")
	sess, err := h.Store.Get(r.Context(), id)
	if errors.Is(err, agentsession.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return nil, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if sess.UserID != user.Username || sess.Status != "active" {
		writeErr(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return sess, true
}

func (h *Handler) browserStatus(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		writeErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	key := browser.AgentBrowserID(sess.ID)
	st := h.Hub.StatusEx(key)
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId": sess.ID,
		"hubId":     key,
		"attached":  st.Attached,
		"url":       st.URL,
		"width":     st.Width,
		"height":    st.Height,
		"takeover":  st.Takeover,
	})
}

// Apply the current assistant policy even if a human opens the browser first.
func (h *Handler) sessionBrowser(w http.ResponseWriter, r *http.Request, sess *agentsession.Session) (*browser.Session, bool) {
	a, err := h.Assistants.ExecutionAssistant(r.Context(), sess.UserID, sess.AssistantID)
	if err != nil || !a.Capabilities.Browser {
		writeErr(w, http.StatusForbidden, "browser capability disabled")
		return nil, false
	}
	if h.Hub == nil || !h.Hub.Configured() {
		writeErr(w, http.StatusServiceUnavailable, browserSetupHint)
		return nil, false
	}
	if a.NetworkTier != policy.NetworkAll && a.NetworkTier != policy.NetworkDevSites {
		writeErr(w, http.StatusForbidden, "browser network disabled")
		return nil, false
	}
	ctx := policy.WithProfile(r.Context(), &policy.Profile{
		AssistantID: a.ID, NetworkTier: a.NetworkTier, NetworkAllowlist: a.NetworkAllowlist,
	})
	bs, err := h.Hub.EnsureAgent(ctx, browser.AgentBrowserID(sess.ID), sess.ID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return nil, false
	}
	return bs, true
}

func (h *Handler) browserScreenshot(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	bs, ok := h.sessionBrowser(w, r, sess)
	if !ok {
		return
	}
	png, err := bs.Engine.Screenshot(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

type takeoverReq struct {
	Enabled bool `json:"enabled"`
}

func (h *Handler) browserTakeover(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.loadOwnedSession(w, r)
	if !ok {
		return
	}
	if h.Hub == nil {
		writeErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	var req takeoverReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	key := browser.AgentBrowserID(sess.ID)
	if req.Enabled {
		bs, ok := h.sessionBrowser(w, r, sess)
		if !ok {
			return
		}
		// Ensure there is a real page frame to screenshot (fresh Chrome is blank).
		if strings.TrimSpace(bs.Engine.URL()) == "" {
			_ = bs.Engine.Navigate(r.Context(), "about:blank")
		}
	}
	if err := h.Hub.SetTakeover(key, req.Enabled); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	st := h.Hub.StatusEx(key)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"attached": st.Attached,
		"takeover": st.Takeover,
		"url":      st.URL,
		"width":    st.Width,
		"height":   st.Height,
	})
}

type browserInputReq struct {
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
		writeErr(w, http.StatusServiceUnavailable, "browser hub not configured")
		return
	}
	key := browser.AgentBrowserID(sess.ID)
	if !h.Hub.Takeover(key) {
		writeErr(w, http.StatusConflict, "takeover not enabled")
		return
	}
	var req browserInputReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	bs, ok := h.sessionBrowser(w, r, sess)
	if !ok {
		return
	}
	var err error
	switch strings.ToLower(strings.TrimSpace(req.Type)) {
	case "click":
		err = bs.Engine.InputClick(r.Context(), req.X, req.Y)
	case "move":
		err = bs.Engine.InputMove(r.Context(), req.X, req.Y)
	case "wheel":
		err = bs.Engine.InputWheel(r.Context(), req.X, req.Y, req.DeltaX, req.DeltaY)
	case "type":
		if req.Text == "" {
			writeErr(w, http.StatusBadRequest, "text is required")
			return
		}
		err = bs.Engine.InputType(r.Context(), req.Text)
	case "key":
		if strings.TrimSpace(req.Key) == "" {
			writeErr(w, http.StatusBadRequest, "key is required")
			return
		}
		err = bs.Engine.InputKey(r.Context(), req.Key)
	default:
		writeErr(w, http.StatusBadRequest, "type must be click|move|wheel|type|key")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": bs.Engine.URL()})
}
