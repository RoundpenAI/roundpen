package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrTakeover    = errors.New("browser under human takeover. Wait for the user to select 交还助手 in the browser panel before continuing")
	ErrPageChanged = errors.New("浏览器页面已断开或切换，请确认最新预览后再操作")
)

// A browser slot is shared by a user's conversations. Only the conversation
// using this attachment may hand it off. Never expose a provider's other tabs.
type agentPage struct {
	tabRevision               uint64
	chatID, id                string
	previewURL                string
	reopenURL                 string
	takeover, restoring, busy bool
	reason                    string
	resume                    chan struct{}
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
// Private takeover excludes all agent reads, including the owning chat.
func (h *Hub) EnsureAgent(ctx context.Context, id, chatID string, control bool) (*Session, error) {
	h.mu.Lock()
	if h.pausedLocked(id) {
		h.mu.Unlock()
		return nil, ErrTakeover
	}
	h.mu.Unlock()
	s, err := h.ensure(ctx, id, nil)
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
	if p := h.pages[id]; p != nil && p.chatID != chatID {
		return nil, ErrBusy
	}
	if p := h.pages[id]; p == nil {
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
	var keys []string
	for key, p := range h.pages {
		if p.chatID == chatID {
			keys = append(keys, key)
		}
	}
	h.mu.Unlock()
	for _, id := range keys {
		unlock, _ := h.Lock(context.Background(), id)
		if h.AgentSessionID(id) == chatID {
			h.CloseSandbox(id)
		}
		unlock()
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
	Temporary  bool   `json:"temporary,omitempty"`
	Tab        int    `json:"tab,omitempty"`
	TabCount   int    `json:"tabCount,omitempty"`
	Reason     string `json:"reason,omitempty"`
	SaveFailed bool   `json:"saveFailed,omitempty"`
	PageID     string `json:"pageId"`
	Attached   bool   `json:"attached"`
	URL        string `json:"url"`
	ReopenURL  string `json:"reopenUrl,omitempty"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Takeover   bool   `json:"takeover"`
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
	st := AgentPageStatus{PageID: p.id, Takeover: p.takeover, Reason: p.reason}
	if s := h.sessions[id]; s != nil {
		// Playwright keeps the frame URL locally even after the remote
		// browser closes. No navigation or network request during polling.
		if e, ok := s.Engine.(*PlaywrightEngine); ok {
			st.Temporary = s.Profile.StatePath == ""
			st.SaveFailed = e.saveFailed.Load()
			var rev uint64
			st.Tab, st.TabCount, rev = e.tabInfo()
			if st.TabCount > 0 && p.tabRevision != 0 && p.tabRevision != rev {
				p.renew()
				st.PageID = p.id
			}
			p.tabRevision = rev
		}
		raw := s.Engine.URL()
		if engineConnected(s.Engine) && (isPage(raw) || st.TabCount > 1 && raw == "about:blank") {
			// Invalidate a preview if the agent navigated since it was shown.
			// Once handed off, keep the input stream through human navigation.
			if !p.takeover && p.previewURL != "" && p.previewURL != raw {
				p.renew()
				st.PageID = p.id
			}
			p.previewURL, p.reopenURL = raw, ""
			st.Attached, st.URL, st.Width, st.Height = true, PublicURL(raw), s.Width, s.Height
			return st
		}
		p.remember(raw)
	}
	st.ReopenURL = PublicURL(p.reopenURL)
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
		if !enabled && p.takeover {
			if !st.Attached && p.resume != nil {
				return st, ErrPageChanged
			}
			if st.Attached {
				engine := h.sessions[id].Engine
				h.mu.Unlock()
				snap, err := engine.Snapshot(ctx)
				if e, ok := engine.(*PlaywrightEngine); ok && err == nil && snap.NeedsUser == "" {
					e.saveProfile(false)
				}
				h.mu.Lock()
				if h.pages[id] != p || p.id != pageID {
					return st, ErrPageChanged
				}
				if err != nil || snap.NeedsUser != "" {
					return st, ErrStillPrivate
				}
			}
			p.reason, st.Reason = "", ""
			p.signal()
		}
		if s := h.sessions[id]; s != nil {
			if e, ok := s.Engine.(*PlaywrightEngine); ok {
				e.private.Store(enabled)
			}
		}
		p.takeover, st.Takeover = enabled, enabled
		return st, nil
	}
	if !enabled || st.Attached || st.ReopenURL == "" {
		return st, ErrPageChanged
	}
	reopenURL := p.reopenURL
	p.restoring = true
	h.mu.Unlock()
	s, err := h.ensure(ctx, id, p)
	if err == nil {
		if isPage(s.Engine.URL()) {
			err = ErrPageChanged
		} else {
			err = s.Engine.Navigate(ctx, reopenURL)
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
	if e, ok := s.Engine.(*PlaywrightEngine); ok {
		e.private.Store(true)
	}
	p.takeover, st.Takeover = true, true
	return st, nil
}

var ErrBusy = errors.New("浏览器正在执行另一项任务，请稍后重试")
var ErrStillPrivate = errors.New("页面仍需登录或验证，请完成后再交还，或清除登录态退出")
var ErrWaitExpired = errors.New("人工验证已超时，本次浏览器已关闭。请重新核对结果，不要重复提交")

func (p *agentPage) signal() {
	if p.resume != nil {
		close(p.resume)
		p.resume = nil
	}
}

// Lock serializes complete operations, including screenshots, control changes,
// profile replacement and the last input event before handing back.
func (h *Hub) Lock(ctx context.Context, id string) (func(), error) {
	v, _ := h.locks.LoadOrStore(id, make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	}
}

func (h *Hub) ReleaseAgent(chat string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.pages {
		if p.chatID == chat {
			p.busy = false
		}
	}
}

// Claim binds a fresh context on conversation or identity changes. The caller
// holds Lock throughout each operation. The lease spans the entire prompt.
func (h *Hub) Claim(ctx context.Context, id, chat string, src Source, profile Profile) (*Session, error) {
	if chat == "" {
		return nil, ErrPageChanged
	}
	h.mu.Lock()
	p, s := h.pages[id], h.sessions[id]
	if p != nil && p.chatID != chat && (p.busy || p.takeover || p.restoring) {
		h.mu.Unlock()
		return nil, ErrBusy
	}
	if h.pausedLocked(id) {
		h.mu.Unlock()
		return nil, ErrTakeover
	}
	replace := p != nil && p.chatID != chat || s != nil && (p == nil || s.Profile.ID != profile.ID)
	h.mu.Unlock()
	if replace {
		h.CloseSandbox(id)
	}
	h.Bind(id, src, profile)
	sess, err := h.EnsureAgent(ctx, id, chat, true)
	if err != nil {
		return nil, errors.New("浏览器连接或登录态载入失败，请检查连接配置或清除登录态后再试")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if p = h.pages[id]; p == nil || p.chatID != chat || h.sessions[id] != sess {
		return nil, ErrPageChanged
	}
	p.busy = true
	return sess, nil
}

// WithAgent suspends the *current* tool on an authentication barrier. On
// release, only a new observation is allowed. Never replay the action.
func (h *Hub) WithAgent(ctx context.Context, id, chat, user, assistant string, src Source, profile Profile, action func(*Session) (string, error)) (string, error) {
	unlock, err := h.Lock(ctx, id)
	if err != nil {
		return "", err
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	s, err := h.Claim(ctx, id, chat, src, profile)
	if err != nil {
		return "", err
	}
	before, err := s.Engine.Snapshot(ctx)
	if err != nil {
		return "", errors.New("无法确认浏览器页面，请刷新快照")
	}
	snap := before
	var result string
	var actionErr error
	if before.HTTPStatus == 429 {
		return "", errors.New("站点正在限流，已停止，请稍后再试")
	}
	if before.NeedsUser == "" {
		if !allowedPage(ctx, s.Engine.URL()) {
			return "", ErrOutsidePolicy
		}
		if target, ok := ctx.Value(targetKey{}).(actionTarget); ok {
			observed, err := makeTarget(ctx, s, before)
			if err != nil || target != observed {
				return "", ErrPageChanged
			}
		}
		result, actionErr = action(s)
		snap, err = s.Engine.Snapshot(ctx)
		if err != nil {
			return "", errors.New("未能核对操作后的页面，请先读取快照，勿重复提交")
		}
	}
	if snap.HTTPStatus == 429 {
		return "", errors.New("站点限流 HTTP 429，已停止，请稍后再试")
	}
	if snap.NeedsUser == "" {
		if actionErr != nil {
			return "", errors.New("浏览器操作未确认，请重新读取快照核对结果，勿重复提交")
		}
		if !allowedPage(ctx, s.Engine.URL()) {
			return "", ErrOutsidePolicy
		}
		if _, ok := ctx.Value(targetKey{}).(actionTarget); ok {
			raw, _ := json.Marshal(struct {
				Snapshot
				Note string `json:"note"`
			}{snap, "Action dispatched once. Check the observation for a receipt. Do not infer success or retry without evidence."})
			return string(raw), nil
		}
		return result, nil
	}
	h.mu.Lock()
	p := h.pages[id]
	if p == nil || h.sessions[id] != s || p.chatID != chat {
		h.mu.Unlock()
		return "", ErrPageChanged
	}
	if e, ok := s.Engine.(*PlaywrightEngine); ok {
		e.private.Store(true)
	}
	p.takeover, p.reason, p.resume = true, snap.NeedsUser, make(chan struct{})
	p.renew()
	done := p.resume
	h.mu.Unlock()
	unlock()
	unlock = nil
	completed := false
	if h.OnVerification != nil {
		finish := h.OnVerification(user, assistant, chat, snap.NeedsUser)
		if finish != nil {
			defer func() { finish(completed) }()
		}
	}
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		h.endWait(id, p, done)
		return "", ctx.Err()
	case <-timer.C:
		h.endWait(id, p, done)
		return "", ErrWaitExpired
	case <-done:
	}
	unlock, err = h.Lock(ctx, id)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	live := h.pages[id] == p && !p.takeover && h.sessions[id] != nil
	s = h.sessions[id]
	h.mu.Unlock()
	if !live {
		return "", ErrPageChanged
	}
	after, err := s.Engine.Snapshot(ctx)
	if err != nil || after.NeedsUser != "" {
		return "", ErrStillPrivate
	}
	if !allowedPage(ctx, s.Engine.URL()) {
		return "", ErrOutsidePolicy
	}
	completed = true
	raw, _ := json.Marshal(struct {
		Snapshot
		Handoff   string `json:"handoff"`
		Attempted bool   `json:"actionAttempted"`
	}{after, "Verify this new snapshot. Never repeat an uncertain submission.", before.NeedsUser == ""})
	return string(raw), nil
}

// Revoke removes the checkpoint after Close has drained pending writes.
func (h *Hub) Revoke(id, chat string, profile Profile) error {
	owner := h.AgentSessionID(id)
	if owner != "" && owner != chat {
		return ErrBusy
	}
	if owner == chat {
		h.mu.Lock()
		live := h.sessions[id]
		h.mu.Unlock()
		h.CloseSandbox(id)
		if live != nil {
			if live.Profile.StatePath == "" {
				return nil
			}
			profile = live.Profile
		}
	}
	if err := os.Remove(profile.StatePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type pagePolicyKey struct{}

var ErrOutsidePolicy = errors.New("当前页面超出助手授权范围，请由本人检查跳转目标")

func WithPagePolicy(ctx context.Context, allowed func(string) bool) context.Context {
	return context.WithValue(ctx, pagePolicyKey{}, allowed)
}
func allowedPage(ctx context.Context, raw string) bool {
	f, _ := ctx.Value(pagePolicyKey{}).(func(string) bool)
	return !isPage(raw) || f == nil || f(raw)
}

type targetKey struct{}

func HasActionTarget(ctx context.Context) bool {
	_, ok := ctx.Value(targetKey{}).(actionTarget)
	return ok
}

type actionTarget struct {
	engine  Engine
	version [32]byte
}

func makeTarget(ctx context.Context, s *Session, snap Snapshot) (actionTarget, error) {
	// Hash in memory only. A change of focused field, form contents, action,
	// visible amount, destination or underlying document voids the approval.
	if snap.NeedsUser != "" || !isPage(s.Engine.URL()) {
		return actionTarget{}, ErrTakeover
	}
	data, err := s.Engine.Evaluate(ctx, `[performance.timeOrigin,location.href,document.body.innerText,
        document.activeElement?.getAttribute('data-rp-ref'),
        [...document.forms].map(f=>[f.method,f.action]),
        [...document.querySelectorAll('input:not([type=password]):not([type=hidden]),textarea,select')].map(e=>[e.name,e.value,e.checked])]`)
	if err != nil {
		return actionTarget{}, ErrPageChanged
	}
	hash := sha256.Sum256(data)
	return actionTarget{s.Engine, hash}, nil
}

// PrepareAction captures the exact page before requesting one-shot permission.
// The returned binding travels only in memory and is checked under Lock.
func (h *Hub) PrepareAction(ctx context.Context, id, chat, ref string) (string, func(context.Context) context.Context, error) {
	unlock, err := h.Lock(ctx, id)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	st := h.AgentStatus(id, chat)
	if st.Takeover || !st.Attached {
		return "", nil, ErrPageChanged
	}
	h.mu.Lock()
	s := h.sessions[id]
	h.mu.Unlock()
	if s == nil {
		return "", nil, ErrPageChanged
	}
	snap, err := s.Engine.Snapshot(ctx)
	if err != nil {
		return "", nil, ErrPageChanged
	}
	target, err := makeTarget(ctx, s, snap)
	if err != nil {
		return "", nil, err
	}
	title := PublicURL(snap.URL)
	if ref != "" {
		found := false
		for _, n := range snap.Nodes {
			if n.Ref == ref && !n.Disabled {
				title += " · " + n.Role + " " + n.Name
				found = true
				break
			}
		}
		if !found {
			return "", nil, ErrPageChanged
		}
	}
	return title, func(c context.Context) context.Context { return context.WithValue(c, targetKey{}, target) }, nil
}

func (h *Hub) endWait(id string, p *agentPage, done chan struct{}) {
	unlock, _ := h.Lock(context.Background(), id)
	defer unlock()
	h.mu.Lock()
	stale := h.pages[id] == p && p.resume == done
	h.mu.Unlock()
	if stale {
		h.CloseSandbox(id)
	}
}
