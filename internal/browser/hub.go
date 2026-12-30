package browser

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
)

const cdpReadyWait = 45 * time.Second

// Hub owns per-key browser Sessions attached via a Runtime (CDP provider).
type Hub struct {
	mu        sync.Mutex
	sessions  map[string]*Session
	takeovers map[string]bool // a remote disconnect does not release human control
	attaching map[string]chan struct{}
	dataDir   string
	logger    *slog.Logger

	sources  map[string]Source  // hub key → CDP source
	profiles map[string]Profile // hub key → user-data profile
	cfg      *config.Config
	dial     PortDialer
	driver   *pwDriver
	// tokenLookup resolves a sandbox id to its stored browser token
	// (sandbox.Metadata["browserToken"]); wired in cmd/roundpend.
	tokenLookup func(sandboxID string) string
	// sourceResolver resolves a hub key to the user's configured CDP source
	// from the settings catalog. Falls back to DefaultSource(cfg) when nil or
	// when the resolver returns ok=false.
	sourceResolver func(key string) (Source, bool)
	// profileResolver resolves a hub key to a user-data Profile when none was
	// recorded via SetProfile. Falls back to an ephemeral profile.
	profileResolver func(key string) (Profile, bool)

	newEngine func(userDataDir string, width, height int) (Engine, error)
}

// Session is one controllable browser attach: a Runtime, a Profile, and one
// or more Tabs (currently a single active tab). Agent tools operate on the
// active tab only.
type Session struct {
	ID        string // hub key
	SandboxID string // alias of ID (legacy field name used by callers)
	Runtime   Runtime
	Profile   Profile
	Tabs      []Tab
	ActiveTab string

	Engine  Engine
	Width   int
	Height  int
	release func()
}

// NewHub returns a session hub. dataDir holds per-session scratch dirs and
// browser-profiles storage state.
func NewHub(dataDir string, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		sessions:  map[string]*Session{},
		takeovers: make(map[string]bool),
		attaching: make(map[string]chan struct{}),
		dataDir:   dataDir,
		logger:    logger,
		driver:    &pwDriver{},
	}
}

// ProfileRoot is the directory that holds per-user Profile storage state.
func (h *Hub) ProfileRoot() string {
	if h == nil || h.dataDir == "" {
		return ""
	}
	return filepath.Join(h.dataDir, "browser-profiles")
}

// SetConfig supplies live process config (provider can change via settings apply).
func (h *Hub) SetConfig(cfg *config.Config) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cfg = cfg
	h.mu.Unlock()
}

// SetTokenLookup supplies sandbox metadata lookup for the browserless token.
// The callback runs outside the hub lock, so it is safe for it to touch
// sandbox or hub state.
func (h *Hub) SetTokenLookup(f func(sandboxID string) string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.tokenLookup = f
	h.mu.Unlock()
}

// SetSourceResolver supplies a callback that resolves a hub key to the user's
// configured CDP source from the settings catalog. When set, attach uses it
// before falling back to the process config, so a user-configured remote or
// cloud endpoint is never silently overridden by the docker default.
func (h *Hub) SetSourceResolver(f func(key string) (Source, bool)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.sourceResolver = f
	h.mu.Unlock()
}

// SetProfileResolver supplies a callback that resolves a hub key to a
// user-data Profile when SetProfile was not called for that key.
func (h *Hub) SetProfileResolver(f func(key string) (Profile, bool)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.profileResolver = f
	h.mu.Unlock()
}

// browserToken returns the browserless token stored for a sandbox; the lookup
// runs outside h.mu so it cannot deadlock against other Hub methods.
func (h *Hub) browserToken(sandboxID string) string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	lookup := h.tokenLookup
	h.mu.Unlock()
	if lookup == nil {
		return ""
	}
	return lookup(sandboxID)
}

// SetSource records the CDP source a hub key attaches with. The control plane
// calls it whenever it resolves a user's browser environment; a key with no
// record falls back to the process config / sourceResolver.
func (h *Hub) SetSource(key string, src Source) {
	h.mu.Lock()
	if h.sources == nil {
		h.sources = map[string]Source{}
	}
	h.sources[key] = src
	h.mu.Unlock()
}

// ForgetSource drops a key's recorded CDP source (sandbox teardown).
func (h *Hub) ForgetSource(key string) {
	h.mu.Lock()
	delete(h.sources, key)
	h.mu.Unlock()
}

// SetProfile records the user-data Profile a hub key's Sessions should use.
func (h *Hub) SetProfile(key string, profile Profile) {
	h.mu.Lock()
	if h.profiles == nil {
		h.profiles = map[string]Profile{}
	}
	h.profiles[key] = profile
	h.mu.Unlock()
}

// ForgetProfile drops a key's recorded user-data Profile.
func (h *Hub) ForgetProfile(key string) {
	h.mu.Lock()
	delete(h.profiles, key)
	h.mu.Unlock()
}

// Bind records both the CDP Source and user-data Profile for a hub key.
func (h *Hub) Bind(key string, src Source, profile Profile) {
	h.SetSource(key, src)
	h.SetProfile(key, profile)
}

// SetDialer supplies sandbox port dialing for the docker provider.
func (h *Hub) SetDialer(d PortDialer) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.dial = d
	h.mu.Unlock()
}

// CloseSandbox tears down the session for a sandbox (Stop/Delete).
func (h *Hub) CloseSandbox(id string) {
	if h == nil || id == "" {
		return
	}
	h.mu.Lock()
	delete(h.sources, id)
	delete(h.profiles, id)
	delete(h.attaching, id)
	sess := h.sessions[id]
	delete(h.sessions, id)
	delete(h.takeovers, id)
	h.mu.Unlock()
	disposeSession(sess)
}

// disposeSession releases a session already removed from the hub map. Closing
// talks to the browser, so it must never run under h.mu.
func disposeSession(sess *Session) {
	if sess == nil {
		return
	}
	if sess.release != nil {
		sess.release()
	}
	if sess.Engine != nil {
		_ = sess.Engine.Close()
	}
}

// Close releases every session.
func (h *Hub) Close() {
	h.mu.Lock()
	ids := make([]string, 0, len(h.sessions))
	for id := range h.sessions {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.CloseSandbox(id)
	}
	h.driver.stop()
}

// Status reports whether a session is attached, without starting a browser.
func (h *Hub) Status(id string) (attached bool, url string, width, height int) {
	st := h.StatusEx(id)
	return st.Attached, st.URL, st.Width, st.Height
}

// SessionStatus is a non-mutating view of a Hub session.
type SessionStatus struct {
	Attached  bool
	URL       string
	Width     int
	Height    int
	Takeover  bool
	Runtime   RuntimeKind
	ProfileID string
	ActiveTab string
}

// StatusEx reports attachment and takeover without starting a browser. A
// session whose upstream browser is gone reads as detached, matching what the
// next Ensure will do (re-attach) instead of advertising a dead page.
func (h *Hub) StatusEx(id string) SessionStatus {
	if h == nil {
		return SessionStatus{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := h.sessions[id]
	if sess == nil || sess.Engine == nil || !engineConnected(sess.Engine) {
		return SessionStatus{Takeover: h.takeovers[id]}
	}
	return SessionStatus{
		Attached:  true,
		URL:       sess.Engine.URL(),
		Width:     sess.Width,
		Height:    sess.Height,
		Takeover:  h.takeovers[id],
		Runtime:   sess.Runtime.Kind,
		ProfileID: sess.Profile.ID,
		ActiveTab: sess.ActiveTab,
	}
}

// SetViewport keeps the dimensions used for takeover coordinates in sync
// with the engine without holding the hub lock during the CDP call.
func (h *Hub) SetViewport(ctx context.Context, sess *Session, width, height int) error {
	if err := sess.Engine.SetViewport(ctx, width, height); err != nil {
		return err
	}
	h.mu.Lock()
	sess.Width, sess.Height = width, height
	h.mu.Unlock()
	return nil
}

// Takeover reports whether the session is under human control.
func (h *Hub) Takeover(id string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.takeovers[id]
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
	if !on {
		delete(h.takeovers, id)
		return nil
	}
	if sess := h.sessions[id]; sess == nil || !engineConnected(sess.Engine) {
		return fmt.Errorf("browser session not attached")
	}
	h.takeovers[id] = true
	return nil
}

// TakeoverEngine never starts a new browser for input meant for a lost page.
func (h *Hub) TakeoverEngine(id string) (Engine, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.takeovers[id] {
		return nil, fmt.Errorf("takeover not enabled")
	}
	sess := h.sessions[id]
	if sess == nil || !engineConnected(sess.Engine) {
		return nil, fmt.Errorf("browser disconnected, reopen the preview")
	}
	return sess.Engine, nil
}

// Ensure serializes attachment per key. Concurrent screenshot and agent
// requests must not open competing contexts writing the same profile.
func (h *Hub) Ensure(ctx context.Context, id string) (*Session, error) {
	if id == "" {
		return nil, fmt.Errorf("session id is required")
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h.mu.Lock()
		sess := h.sessions[id]
		if sess != nil && sess.Engine != nil && engineConnected(sess.Engine) {
			h.mu.Unlock()
			return sess, nil
		}
		if wait := h.attaching[id]; wait != nil {
			h.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		delete(h.sessions, id)
		done := make(chan struct{})
		h.attaching[id] = done
		h.mu.Unlock()

		if sess != nil {
			disposeSession(sess)
			h.logger.Info("browser session dropped", slog.String("sandbox", id),
				slog.String("reason", "upstream browser is gone"))
		}
		sess, err := h.attachReady(ctx, id)
		h.mu.Lock()
		if h.attaching[id] != done {
			// Explicit close while connecting. Do not resurrect this browser.
			close(done)
			h.mu.Unlock()
			disposeSession(sess)
			return nil, fmt.Errorf("browser closed while attaching")
		}
		if err == nil {
			h.sessions[id] = sess
		}
		delete(h.attaching, id)
		close(done)
		h.mu.Unlock()
		if err != nil {
			return nil, err
		}
		h.logger.Info("browser session started",
			slog.String("sandbox", id),
			slog.String("runtime", string(sess.Runtime.Kind)),
			slog.String("profile", sess.Profile.ID),
			slog.String("tab", sess.ActiveTab),
		)
		return sess, nil
	}
}

func (h *Hub) attachReady(ctx context.Context, id string) (*Session, error) {
	if h.newEngine != nil {
		return h.attach(ctx, id)
	}
	wait := cdpReadyWait
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain > 0 && remain < wait {
			wait = remain
		}
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	var last error
	for {
		sess, err := h.attach(ctx, id)
		if err == nil {
			return sess, nil
		}
		last = err
		if !cdpRetryable(err) {
			return nil, err
		}
		if h.logger != nil {
			h.logger.Info("waiting for guest chrome CDP", slog.String("sandbox", id), slog.Any("err", err))
		}
		select {
		case <-ctx.Done():
			return nil, last
		case <-time.After(time.Second):
		}
	}
}

func cdpRetryable(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "requires a sandbox dialer") {
		return false
	}
	for _, needle := range []string{
		"cdp attach",
		"econnrefused",
		"connection refused",
		"connection reset",
		"websocket was closed before the connection was established",
		"socket hang up",
		"timeout",
		"timed out",
		"empty reply",
		"eof",
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func (h *Hub) resolveSource(id string) Source {
	h.mu.Lock()
	src, recorded := h.sources[id]
	cfg := h.cfg
	resolver := h.sourceResolver
	h.mu.Unlock()
	if recorded {
		return src
	}
	if resolver != nil {
		if s, ok := resolver(id); ok {
			return s
		}
	}
	return DefaultSource(cfg)
}

func (h *Hub) resolveProfile(id string) Profile {
	h.mu.Lock()
	profile, recorded := h.profiles[id]
	resolver := h.profileResolver
	root := ""
	if h.dataDir != "" {
		root = filepath.Join(h.dataDir, "browser-profiles")
	}
	h.mu.Unlock()
	if recorded {
		return profile
	}
	if resolver != nil {
		if p, ok := resolver(id); ok {
			return p
		}
	}
	// Ephemeral: no StatePath. Callers that want persistence should SetProfile
	// (or Bind) before Ensure.
	_ = root
	return Profile{ID: "ephemeral:" + id}
}

func (h *Hub) attach(ctx context.Context, id string) (*Session, error) {
	if h.newEngine != nil { // test injection, unchanged
		dir := filepath.Join(h.dataDir, "browser", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		eng, err := h.newEngine(dir, 1280, 800)
		if err != nil {
			return nil, err
		}
		src := h.resolveSource(id)
		profile := h.resolveProfile(id)
		tab := newMainTab()
		return &Session{
			ID: id, SandboxID: id,
			Runtime: ResolveRuntime(id, src), Profile: profile,
			Tabs: []Tab{tab}, ActiveTab: tab.ID,
			Engine: eng, Width: 1280, Height: 800,
		}, nil
	}

	h.mu.Lock()
	dial := h.dial
	driver := h.driver
	h.mu.Unlock()

	if driver == nil {
		driver = &pwDriver{}
	}

	src := h.resolveSource(id)
	profile := h.resolveProfile(id)
	rt := ResolveRuntime(id, src)
	width, height := 1280, 800

	att := pwAttach{
		Width:            width,
		Height:           height,
		StorageStatePath: profile.StatePath,
	}

	sessBase := func(eng Engine, release func()) *Session {
		tab := newMainTab()
		return &Session{
			ID: id, SandboxID: id,
			Runtime: rt, Profile: profile,
			Tabs: []Tab{tab}, ActiveTab: tab.ID,
			Engine: eng, Width: width, Height: height, release: release,
		}
	}

	switch rt.Kind {
	case RuntimeHost:
		if strings.TrimSpace(src.Endpoint) != "" {
			att.Endpoint = src.Endpoint
			if src.Token != "" {
				att.Token = src.Token
			}
			eng, err := newPlaywrightEngine(ctx, driver, att)
			if err != nil {
				return nil, fmt.Errorf("host cdp: %w", err)
			}
			return sessBase(eng, nil), nil
		}
		bin := lookupChrome()
		if bin == "" {
			return nil, fmt.Errorf("host chrome not found (set CHROME_PATH)")
		}
		att.LaunchPath = bin
		eng, err := newPlaywrightEngine(ctx, driver, att)
		if err != nil {
			return nil, fmt.Errorf("host chrome: %w", err)
		}
		return sessBase(eng, nil), nil

	case RuntimeRemote, RuntimeCloud:
		att.Endpoint = src.Endpoint
		att.Token = src.Token
		eng, err := newPlaywrightEngine(ctx, driver, att)
		if err != nil {
			return nil, fmt.Errorf("%s cdp: %w", rt.Kind, err)
		}
		return sessBase(eng, nil), nil

	case RuntimeDocker:
		port := src.Port
		if port <= 0 {
			port = config.DefaultCDPPort
		}
		if dial == nil {
			return nil, fmt.Errorf("docker cdp requires a sandbox dialer")
		}
		localURL, stop, err := startCDPProxy(dial, id, port)
		if err != nil {
			return nil, fmt.Errorf("env cdp: %w", err)
		}
		att.Endpoint = localURL
		att.Token = h.browserToken(id)
		eng, err := newPlaywrightEngine(ctx, driver, att)
		if err != nil {
			stop()
			return nil, fmt.Errorf("env cdp (Browser env :%d not serving CDP): %w", port, err)
		}
		return sessBase(eng, stop), nil
	default:
		return nil, fmt.Errorf("unknown cdp provider %q", rt.Kind)
	}
}
