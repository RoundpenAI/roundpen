package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
)

const cdpConnectTimeout = 12 * time.Second

var errNotConfigured = errors.New("browser is not configured: set a Docker Browserless or remote Chrome CDP endpoint")

type pendingAttach struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

// Hub owns independent browser sessions for chats, users and named resources.
type Hub struct {
	mu       sync.Mutex
	sessions map[string]*Session
	dataDir  string
	logger   *slog.Logger
	cdp      config.CDPConfig
	pending  map[string]*pendingAttach

	newEngine func(userDataDir string, width, height int) (Engine, error)
}

// Session is one attached browser.
type Session struct {
	SandboxID string
	Engine    Engine
	Width     int
	Height    int
	Takeover  bool
	lost      <-chan struct{}

	mu         sync.Mutex
	restricted *restrictedSession
	closed     bool
}

// NewHub returns a session hub. dataDir holds Chrome user-data dirs for host provider.
func NewHub(dataDir string, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		sessions: map[string]*Session{},
		pending:  map[string]*pendingAttach{},
		dataDir:  dataDir,
		logger:   logger,
	}
}

// SetConfig snapshots only the browser settings. A token change also requires
// fresh connections. Do not let an in-flight attach install the previous one.
func (h *Hub) SetConfig(cfg *config.Config) {
	if h == nil {
		return
	}
	var cdp config.CDPConfig
	if cfg != nil {
		cdp = cfg.CDP
	}
	if config.NormalizeCDP(&cdp) != nil {
		cdp = config.CDPConfig{Provider: config.CDPProviderAuto}
	}
	h.mu.Lock()
	if h.cdp == cdp {
		h.mu.Unlock()
		return
	}
	h.cdp = cdp
	old := h.resetLocked()
	h.mu.Unlock()
	for _, sess := range old {
		sess.close()
	}
}

func (h *Hub) Provider() string {
	if h == nil {
		return config.CDPProviderUnconfigured
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return config.ResolveCDPProvider(&config.Config{CDP: h.cdp}, false)
}

func (h *Hub) Configured() bool {
	return h.Provider() != config.CDPProviderUnconfigured
}

func (h *Hub) resetLocked() map[string]*Session {
	for _, p := range h.pending {
		p.cancel()
	}
	clear(h.pending)
	old := h.sessions
	h.sessions = make(map[string]*Session)
	return old
}

// CloseSandbox releases one browser session by its Hub key.
func (h *Hub) CloseSandbox(id string) {
	if h == nil || id == "" {
		return
	}
	h.mu.Lock()
	sess := h.sessions[id]
	delete(h.sessions, id)
	if p := h.pending[id]; p != nil {
		delete(h.pending, id)
		p.cancel()
	}
	h.mu.Unlock()
	if sess == nil {
		return
	}
	sess.close()
}

func (sess *Session) close() {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.closed = true
	if sess.restricted != nil {
		sess.restricted.close()
		sess.restricted = nil
	}
	if sess.Engine != nil {
		_ = sess.Engine.Close()
	}
}

// A remote service may terminate idle WebSockets at any time.
func (sess *Session) attached() bool {
	if sess == nil || sess.Engine == nil {
		return false
	}
	select {
	case <-sess.lost:
		return false
	default:
		return true
	}
}

// SetViewport keeps the dimensions used by the takeover panel in sync.
func (sess *Session) SetViewport(ctx context.Context, width, height int) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if err := sess.Engine.SetViewport(ctx, width, height); err != nil {
		return err
	}
	sess.Width, sess.Height = width, height
	return nil
}

// Close releases every session.
func (h *Hub) Close() {
	h.mu.Lock()
	old := h.resetLocked()
	h.mu.Unlock()
	for _, sess := range old {
		sess.close()
	}
}

// Status reports whether a session is attached, without starting a browser.
func (h *Hub) Status(id string) (attached bool, url string, width, height int) {
	st := h.StatusEx(id)
	return st.Attached, st.URL, st.Width, st.Height
}

// SessionStatus is a non-mutating view of a Hub session.
type SessionStatus struct {
	Attached bool
	URL      string
	Width    int
	Height   int
	Takeover bool
}

// StatusEx reports attachment and takeover without starting a browser.
func (h *Hub) StatusEx(id string) SessionStatus {
	if h == nil {
		return SessionStatus{}
	}
	h.mu.Lock()
	sess := h.sessions[id]
	if !sess.attached() {
		h.mu.Unlock()
		return SessionStatus{}
	}
	takeover := sess.Takeover
	h.mu.Unlock()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closed {
		return SessionStatus{}
	}
	if sess.restricted != nil {
		sess = &sess.restricted.Session
		sess.mu.Lock()
		defer sess.mu.Unlock()
	}
	return SessionStatus{
		Attached: true,
		URL:      sess.Engine.URL(),
		Width:    sess.Width,
		Height:   sess.Height,
		Takeover: takeover,
	}
}

// Takeover reports whether the session is under human control.
func (h *Hub) Takeover(id string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := h.sessions[id]
	return sess.attached() && sess.Takeover
}

// SetTakeover enables or disables human takeover for an existing session.
// If the session is not attached yet, Ensure is required first when enabling.
func (h *Hub) SetTakeover(id string, on bool) error {
	if h == nil {
		return fmt.Errorf("browser hub not configured")
	}
	if id == "" {
		return fmt.Errorf("session id is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := h.sessions[id]
	if !sess.attached() {
		if !on {
			return nil
		}
		return fmt.Errorf("browser session not attached")
	}
	sess.Takeover = on
	return nil
}

// Ensure attaches an independent browser session if needed.
func (h *Hub) Ensure(ctx context.Context, id string) (*Session, error) {
	return h.EnsureAgent(ctx, id, "")
}

func (h *Hub) ensureBase(ctx context.Context, id string) (*Session, error) {
	if id == "" {
		return nil, fmt.Errorf("browser session id is required")
	}
	ctx, cancel := context.WithTimeout(ctx, cdpConnectTimeout)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h.mu.Lock()
		old := h.sessions[id]
		if old.attached() {
			h.mu.Unlock()
			return old, nil
		}
		if p := h.pending[id]; p != nil {
			h.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-p.done:
				if p.err != nil {
					return nil, p.err
				}
				continue
			}
		}
		p := &pendingAttach{done: make(chan struct{}), cancel: cancel}
		h.pending[id] = p
		delete(h.sessions, id)
		cdp := h.cdp
		h.mu.Unlock()

		if old != nil {
			old.close()
		}
		sess, err := h.attach(ctx, id, cdp)
		h.mu.Lock()
		if h.pending[id] != p {
			err = context.Canceled
		} else {
			delete(h.pending, id)
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				h.sessions[id] = sess
			}
		}
		p.err = err
		close(p.done)
		h.mu.Unlock()
		if err != nil {
			if sess != nil {
				sess.close()
			}
			return nil, err
		}
		h.logger.Info("browser session started", slog.String("session", id))
		return sess, nil
	}
}

func (h *Hub) attach(ctx context.Context, id string, cdp config.CDPConfig) (*Session, error) {
	const width, height = 1280, 800
	sess := &Session{SandboxID: id, Width: width, Height: height}
	dir := filepath.Join(h.dataDir, "browser", id)
	if h.newEngine != nil {
		eng, err := h.newEngine(dir, width, height)
		if err != nil {
			return nil, err
		}
		sess.Engine = eng
		return sess, nil
	}
	if !config.BrowserConfigured(&config.Config{CDP: cdp}) {
		return nil, errNotConfigured
	}
	var engine *chromeEngine
	var err error
	if cdp.Provider == config.CDPProviderHost && cdp.Endpoint == "" {
		engine, err = newChromeEngine(dir, width, height)
	} else {
		engine, err = newRemoteEngine(ctx, cdp, width, height)
	}
	if err != nil {
		return nil, err
	}
	sess.Engine = engine
	sess.lost = engine.ctx.Done()
	return sess, nil
}
