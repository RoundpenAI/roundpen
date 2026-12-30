package browser

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

var (
	ErrTakeover    = errors.New("browser under human takeover. Wait for the user to select 交还助手 in the browser panel before continuing")
	ErrPageChanged = errors.New("浏览器页面已断开或切换，请确认最新预览后再操作")
)

// A browser slot is shared by a user's conversations. Only the conversation
// using this attachment may hand it off. Never expose a provider's other tabs.
type agentPage struct {
	chatID, id          string
	previewURL          string
	reopenURL           string
	takeover, restoring bool
}

func (p *agentPage) renew() { p.id = uuid.NewString() }

// Only keep a server-observed destination in memory, never a client-supplied
// address. A blank replacement after a disconnect must not erase it.
func (p *agentPage) remember(raw string) {
	if !isPage(raw) {
		return
	}
	p.reopenURL = ""
	u, err := url.Parse(raw)
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil {
		p.reopenURL = raw
	}
}

func isPage(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s != "" && !strings.HasPrefix(s, "about:blank") && !strings.HasPrefix(s, "chrome-error:")
}

func (h *Hub) pausedLocked(id string) bool {
	p := h.pages[id]
	return p != nil && (p.takeover || p.restoring)
}

// EnsureAgent binds the panel to the actual browser used by browser_* tools.
// Reads during takeover may inspect a live page, but cannot replace a lost one.
func (h *Hub) EnsureAgent(ctx context.Context, id, chatID string, control bool) (*Session, error) {
	h.mu.Lock()
	if h.pausedLocked(id) {
		p, s := h.pages[id], h.sessions[id]
		canRead := !control && p.chatID == chatID && !p.restoring && s != nil && engineConnected(s.Engine)
		h.mu.Unlock()
		if canRead {
			return s, nil
		}
		return nil, ErrTakeover
	}
	h.mu.Unlock()
	s, err := h.Ensure(ctx, id)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pausedLocked(id) {
		return nil, ErrTakeover
	}
	if h.sessions[id] != s {
		return nil, ErrPageChanged
	}
	if p := h.pages[id]; p == nil || p.chatID != chatID && control {
		p = &agentPage{chatID: chatID}
		p.renew()
		h.pages[id] = p
	}
	return s, nil
}

// ForgetAgent releases a deleted conversation's pause even if its browser
// provider has changed since it last ran.
func (h *Hub) ForgetAgent(chatID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, p := range h.pages {
		if p.chatID == chatID {
			delete(h.pages, key)
		}
	}
}

func (h *Hub) AgentSessionID(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.pages[id]; p != nil {
		return p.chatID
	}
	return ""
}

type AgentPageStatus struct {
	PageID    string `json:"pageId"`
	Attached  bool   `json:"attached"`
	URL       string `json:"url"`
	ReopenURL string `json:"reopenUrl,omitempty"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Takeover  bool   `json:"takeover"`
}

func (h *Hub) AgentStatus(id, chatID string) AgentPageStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agentStatusLocked(id, chatID)
}

func (h *Hub) agentStatusLocked(id, chatID string) AgentPageStatus {
	p := h.pages[id]
	if p == nil || p.chatID != chatID || p.restoring {
		return AgentPageStatus{}
	}
	st := AgentPageStatus{PageID: p.id, Takeover: p.takeover}
	if s := h.sessions[id]; s != nil {
		// Playwright keeps the frame URL locally even after the remote
		// browser closes. No navigation or network request during polling.
		raw := s.Engine.URL()
		if engineConnected(s.Engine) && isPage(raw) {
			// Invalidate a preview if the agent navigated since it was shown.
			// Once handed off, keep the input stream through human navigation.
			if !p.takeover && p.previewURL != "" && p.previewURL != raw {
				p.renew()
				st.PageID = p.id
			}
			p.previewURL, p.reopenURL = raw, ""
			st.Attached, st.URL, st.Width, st.Height = true, raw, s.Width, s.Height
			return st
		}
		p.remember(raw)
	}
	st.ReopenURL = p.reopenURL
	return st
}

// AgentEngine never creates a context for a screenshot or stale input.
func (h *Hub) AgentEngine(id, chatID, pageID string, input bool) (Engine, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.agentStatusLocked(id, chatID)
	if !st.Attached || pageID != st.PageID || input && !st.Takeover {
		return nil, ErrPageChanged
	}
	return h.sessions[id].Engine, nil
}

// SetAgentTakeover only changes control of the exact attachment shown. A
// separate, explicit reopen request can reload a lost page once, never clicks
// or form submissions. Reserve the slot while CDP work runs outside h.mu.
func (h *Hub) SetAgentTakeover(ctx context.Context, id, chatID, pageID string, enabled, reopen bool) (AgentPageStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.agentStatusLocked(id, chatID)
	if pageID == "" || st.PageID != pageID {
		return st, ErrPageChanged
	}
	p := h.pages[id]
	if !reopen {
		if enabled && !st.Attached {
			return st, ErrPageChanged
		}
		p.takeover, st.Takeover = enabled, enabled
		return st, nil
	}
	if !enabled || st.Attached || st.ReopenURL == "" {
		return st, ErrPageChanged
	}
	p.restoring = true
	h.mu.Unlock()
	s, err := h.ensure(ctx, id, p)
	if err == nil {
		if isPage(s.Engine.URL()) {
			err = ErrPageChanged
		} else {
			err = s.Engine.Navigate(ctx, st.ReopenURL)
		}
	}
	h.mu.Lock()
	p.restoring = false
	if h.pages[id] != p {
		return AgentPageStatus{}, ErrPageChanged
	}
	if err != nil {
		return AgentPageStatus{}, err
	}
	st = h.agentStatusLocked(id, chatID)
	if h.sessions[id] != s || !st.Attached {
		return st, ErrPageChanged
	}
	p.reopenURL = ""
	p.takeover, st.Takeover = true, true
	return st, nil
}
