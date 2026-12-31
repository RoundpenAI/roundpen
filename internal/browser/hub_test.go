package browser

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
)

type recDial struct {
	mu sync.Mutex
	n  int
	id string
}

func (r *recDial) Dial(_ context.Context, sandboxID string, destPort int) (net.Conn, error) {
	r.mu.Lock()
	r.n++
	r.id = sandboxID
	r.mu.Unlock()
	_ = destPort
	return nil, fmt.Errorf("dialed")
}

// snapshot reads the recorder under its lock; the proxy dials from its own
// goroutines while the test inspects them.
func (r *recDial) snapshot() (int, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n, r.id
}

func TestHubAttachDockerWithoutDialer(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	h.SetConfig(&config.Config{
		Backend: "docker",
		CDP:     config.CDPConfig{Provider: config.CDPProviderDocker, Port: 9222},
	})
	_, err := h.Ensure(t.Context(), "sb-1")
	if err == nil {
		t.Fatal("expected docker cdp to fail without a dialer")
	}
}

func TestAgentBrowserID(t *testing.T) {
	if got := AgentBrowserID("abc"); got != "sysagent-abc" {
		t.Fatalf("got %q", got)
	}
	if got := AgentBrowserID("sysagent-abc"); got != "sysagent-abc" {
		t.Fatalf("got %q", got)
	}
}

func TestHubTakeover(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	eng := &fakeEngine{url: "https://example.test/"}
	h.newEngine = func(string, int, int) (Engine, error) { return eng, nil }
	id := AgentBrowserID("s1")
	if _, err := h.EnsureAgent(t.Context(), id, "s1", true); err != nil {
		t.Fatal(err)
	}
	if h.Takeover(id) {
		t.Fatal("expected no takeover")
	}
	page := h.AgentStatus(id, "s1")
	if _, err := h.SetAgentTakeover(t.Context(), id, "s1", page.PageID, true, false); err != nil {
		t.Fatal(err)
	}
	st := h.StatusEx(id)
	if !st.Takeover || !st.Attached {
		t.Fatalf("status %#v", st)
	}
	if _, err := h.SetAgentTakeover(t.Context(), id, "s1", page.PageID, false, false); err != nil {
		t.Fatal(err)
	}
	if h.Takeover(id) {
		t.Fatal("expected takeover cleared")
	}
}

func TestHubDockerDialsGivenSandbox(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	h.SetConfig(&config.Config{
		Backend: "docker",
		CDP:     config.CDPConfig{Provider: config.CDPProviderDocker, Port: 9222},
	})
	d := &recDial{}
	h.SetDialer(d)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := h.Ensure(ctx, "sb-browser")
	if err == nil {
		t.Fatal("expected CDP attach to fail without a guest")
	}
	n, id := d.snapshot()
	if id != "sb-browser" {
		t.Fatalf("dialed sandbox %q (n=%d) err=%v", id, n, err)
	}
}

func TestHubBrowserTokenUsesLookup(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	h.SetTokenLookup(func(id string) string {
		if id != "sb-1" {
			t.Fatalf("lookup id = %q", id)
		}
		return "tok-1"
	})
	if got := h.browserToken("sb-1"); got != "tok-1" {
		t.Fatalf("browserToken = %q, want tok-1", got)
	}
	h2 := NewHub(t.TempDir(), nil)
	if got := h2.browserToken("sb-1"); got != "" {
		t.Fatalf("empty lookup should yield empty token, got %q", got)
	}
}

// droppableEngine is a fakeEngine whose upstream link can be severed, the way
// a remote browserless reaps an idle browser.
type droppableEngine struct {
	fakeEngine
	connected atomic.Bool
	closed    atomic.Int32
}

func newDroppableEngine() *droppableEngine {
	e := &droppableEngine{}
	e.connected.Store(true)
	return e
}

func (e *droppableEngine) IsConnected() bool { return e.connected.Load() }

func (e *droppableEngine) Close() error {
	e.closed.Add(1)
	e.connected.Store(false)
	return nil
}

func TestHubEnsureReattachesDroppedBrowser(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	var engines []*droppableEngine
	h.newEngine = func(string, int, int) (Engine, error) {
		eng := newDroppableEngine()
		engines = append(engines, eng)
		return eng, nil
	}
	id := AgentBrowserID("s1")
	first, err := h.Ensure(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(engines) != 1 {
		t.Fatalf("attaches = %d, want 1", len(engines))
	}

	// The upstream browser is gone: the cached engine must not be handed out
	// again, and status must stop advertising the dead page.
	engines[0].connected.Store(false)
	if st := h.StatusEx(id); st.Attached {
		t.Fatalf("status %#v, want detached", st)
	}
	second, err := h.Ensure(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if second.Engine == first.Engine {
		t.Fatal("Ensure handed out the dead engine")
	}
	if len(engines) != 2 {
		t.Fatalf("attaches = %d, want 2 (one re-attach)", len(engines))
	}
	if got := engines[0].closed.Load(); got != 1 {
		t.Fatalf("dead engine closed %d times, want 1", got)
	}
	if st := h.StatusEx(id); !st.Attached {
		t.Fatalf("status %#v, want attached after re-attach", st)
	}
}

func TestCDPRetryable(t *testing.T) {
	// The docker provider wraps attach failures around the playwright error;
	// the guest browser is not serving CDP yet while browserless boots.
	if !cdpRetryable(fmt.Errorf("env cdp (Browser env :3000 not serving CDP): cdp attach: connect ECONNREFUSED 127.0.0.1:39999")) {
		t.Fatal("docker attach refused should retry")
	}
	if !cdpRetryable(fmt.Errorf("env cdp (Browser env :3000 not serving CDP): cdp attach: WebSocket was closed before the connection was established")) {
		t.Fatal("browserless not ready should retry")
	}
	if cdpRetryable(fmt.Errorf("docker cdp requires a sandbox dialer")) {
		t.Fatal("missing dialer should not retry")
	}
}

func TestTakeoverSurvivesDisconnect(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	ctx := t.Context()
	const key, chat, target = "browser-a", "s1", "https://example.test/form?tab=1#step"
	var attaches int
	h.newEngine = func(string, int, int) (Engine, error) {
		attaches++
		return newDroppableEngine(), nil
	}
	first, err := h.EnsureAgent(ctx, key, chat, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Engine.Navigate(ctx, target); err != nil {
		t.Fatal(err)
	}
	page := h.AgentStatus(key, chat)
	if _, err := h.SetAgentTakeover(ctx, key, chat, page.PageID, true, false); err != nil {
		t.Fatal(err)
	}
	first.Engine.(*droppableEngine).connected.Store(false)
	if st := h.AgentStatus(key, chat); st.Attached || !st.Takeover || st.ReopenURL != PublicURL(target) {
		t.Fatalf("disconnected status: %+v", st)
	}
	if _, err := h.EnsureAgent(ctx, key, chat, false); err != ErrTakeover {
		t.Fatalf("agent snapshot replaced a lost page during takeover: %v", err)
	}
	for _, input := range []bool{true, false} {
		if _, err := h.AgentEngine(key, chat, page.PageID, input); err != ErrPageChanged {
			t.Fatalf("stale input/preview should fail: %v", err)
		}
	}
	if _, err := h.SetAgentTakeover(ctx, key, chat, page.PageID, true, false); err != ErrPageChanged || attaches != 1 {
		t.Fatalf("lost page implicitly replaced: %v attaches=%d", err, attaches)
	}
	st, err := h.SetAgentTakeover(ctx, key, chat, page.PageID, true, true)
	if err != nil || attaches != 2 || !st.Attached || !st.Takeover || st.URL != PublicURL(target) || page.PageID == st.PageID {
		t.Fatalf("reopen failed: %+v, %v attaches=%d", st, err, attaches)
	}
	if _, err := h.AgentEngine(key, chat, page.PageID, true); err == nil {
		t.Fatal("accepted input queued for previous page")
	}
	if e, err := h.AgentEngine(key, chat, st.PageID, true); err != nil || e == first.Engine || e.URL() != target {
		t.Fatalf("unexpected takeover engine: %v", err)
	}
	h.CloseSandbox(key)
	if h.Takeover(key) || h.AgentStatus(key, chat) != (AgentPageStatus{}) {
		t.Fatal("explicit close must clear takeover and last location")
	}
}

func TestHubConcurrentEnsureSharesOneAttach(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	var attaches atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h.newEngine = func(string, int, int) (Engine, error) {
		if attaches.Add(1) == 1 {
			close(started)
		}
		<-release
		return newDroppableEngine(), nil
	}
	results := make(chan *Session, 8)
	for range cap(results) {
		go func() {
			s, _ := h.Ensure(t.Context(), "browser-a")
			results <- s
		}()
	}
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.Ensure(ctx, "browser-a"); err != context.Canceled {
		t.Errorf("cancelled wait returned %v", err)
	}
	close(release)
	first := <-results
	for i := 1; i < cap(results); i++ {
		if s := <-results; s == nil || s != first {
			t.Error("concurrent calls did not share one session")
		}
	}
	if attaches.Load() != 1 {
		t.Fatalf("got %d attaches", attaches.Load())
	}
}

func TestAgentPageTracksConversationAndPreview(t *testing.T) {
	ctx := t.Context()
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	e := newDroppableEngine()
	h.newEngine = func(string, int, int) (Engine, error) { return e, nil }
	const key = "browser-user"
	if _, err := h.EnsureAgent(ctx, key, "first", true); err != nil {
		t.Fatal(err)
	}
	_ = e.Navigate(ctx, "about:blank")
	st := h.AgentStatus(key, "first")
	if st.Attached || st.URL != "" || st.ReopenURL != "" {
		t.Fatalf("blank page exposed: %+v", st)
	}
	if _, err := h.SetAgentTakeover(ctx, key, "first", st.PageID, true, false); err != ErrPageChanged {
		t.Fatalf("blank takeover: %v", err)
	}
	_ = e.Navigate(ctx, "https://example.test/start")
	st = h.AgentStatus(key, "first")
	_ = e.Navigate(ctx, "https://example.test/next")
	if _, err := h.SetAgentTakeover(ctx, key, "first", st.PageID, true, false); err != ErrPageChanged {
		t.Fatalf("stale preview accepted: %v", err)
	}
	st = h.AgentStatus(key, "first")
	if _, err := h.EnsureAgent(ctx, key, "second", true); err != ErrBusy {
		t.Fatal("unclaimed context reused across chats")
	}
	h.newEngine = func(string, int, int) (Engine, error) { return newDroppableEngine(), nil }
	next, err := h.Claim(ctx, key, "second", Source{}, Profile{ID: "ephemeral"})
	if err != nil {
		t.Fatal(err)
	}
	_ = next.Engine.Navigate(ctx, "https://example.test/second")
	if h.AgentSessionID(key) != "second" || h.AgentStatus(key, "first") != (AgentPageStatus{}) {
		t.Fatal("old conversation sees new page")
	}
	if _, err := h.AgentEngine(key, "first", st.PageID, false); err != ErrPageChanged {
		t.Fatal("old conversation can access new screenshot")
	}
	second := h.AgentStatus(key, "second")
	if _, err := h.SetAgentTakeover(ctx, key, "second", second.PageID, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetAgentTakeover(ctx, key, "first", st.PageID, false, false); err != ErrPageChanged {
		t.Fatal("stale client released a different conversation's takeover")
	}
	if _, err := h.EnsureAgent(ctx, key, "first", true); err != ErrTakeover {
		t.Fatal("other conversation can mutate page under takeover")
	}
	h.ForgetAgent("second")
	if h.Takeover(key) || h.AgentSessionID(key) != "" {
		t.Fatal("deleted conversation still controls the browser")
	}
}

func TestAgentReopenAfterBlankReplacement(t *testing.T) {
	ctx := t.Context()
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	h.newEngine = func(string, int, int) (Engine, error) { return newDroppableEngine(), nil }
	const key, chat, target = "browser-user", "chat", "https://example.test/start"
	s, err := h.EnsureAgent(ctx, key, chat, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Engine.Navigate(ctx, target)
	s.Engine.(*droppableEngine).connected.Store(false)
	// The next agent snapshot may already have attached an empty page
	// before a user ever opens the panel.
	if _, err := h.EnsureAgent(ctx, key, chat, false); err != nil {
		t.Fatal(err)
	}
	st := h.AgentStatus(key, chat)
	if st.Attached || st.ReopenURL != PublicURL(target) {
		t.Fatalf("forgot original URL on agent reconnect: %+v", st)
	}
	if got, err := h.SetAgentTakeover(ctx, key, chat, st.PageID, true, true); err != nil || got.URL != target {
		t.Fatalf("reopen on existing replacement: %+v %v", got, err)
	}
}

func TestAgentReopenRejectsUnsafeURLs(t *testing.T) {
	for _, raw := range []string{"", "about:blank#empty", "chrome-error://chromewebdata/", "data:text/html,hi", "file:///tmp/test", "javascript:alert(1)", "https://name:pw@example.test", "https:///empty"} {
		p := agentPage{}
		p.remember(raw)
		if p.reopenURL != "" {
			t.Errorf("unsafe reopen: %q", p.reopenURL)
		}
	}
}

func TestAgentReopenReservesControlAndRestoresOnFailure(t *testing.T) {
	ctx := t.Context()
	h := NewHub(t.TempDir(), nil)
	t.Cleanup(h.Close)
	const key, chat, target = "browser-user", "chat", "https://example.test/"
	e := newDroppableEngine()
	start, release := make(chan struct{}), make(chan struct{})
	h.newEngine = func(string, int, int) (Engine, error) {
		if e.IsConnected() {
			return e, nil
		}
		close(start)
		<-release
		return nil, fmt.Errorf("unavailable")
	}
	if _, err := h.EnsureAgent(ctx, key, chat, true); err != nil {
		t.Fatal(err)
	}
	_ = e.Navigate(ctx, target)
	e.connected.Store(false)
	st := h.AgentStatus(key, chat)
	errCh := make(chan error, 1)
	go func() {
		_, err := h.SetAgentTakeover(ctx, key, chat, st.PageID, true, true)
		errCh <- err
	}()
	<-start
	if _, err := h.SetAgentTakeover(ctx, key, chat, st.PageID, true, true); err != ErrPageChanged {
		t.Error("concurrent reopen not rejected")
	}
	if _, err := h.EnsureAgent(ctx, key, chat, true); err != ErrTakeover {
		t.Error("agent interrupted reopen")
	}
	close(release)
	if err := <-errCh; err == nil || h.Takeover(key) || h.AgentStatus(key, chat).ReopenURL != target {
		t.Fatalf("reopen failed to release control or lost URL: %v", err)
	}
}
