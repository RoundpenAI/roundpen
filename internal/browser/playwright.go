// internal/browser/playwright.go
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
)

const (
	pwNavTimeout    = 45 * time.Second
	pwActionTimeout = 5 * time.Second
)

// Keep the Playwright timeout within the caller's remaining budget. A zero
// timeout in Playwright disables its deadline.
func timeoutMS(ctx context.Context, limit time.Duration) float64 {
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline))
	}
	return float64(max(1, limit.Milliseconds()))
}

// Share a running driver, but allow a subsequent start after an installation
// or startup failure (for example, an interrupted first download).
type pwDriver struct {
	mu sync.Mutex
	pw *playwright.Playwright
}

func (d *pwDriver) get() (*playwright.Playwright, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pw != nil {
		return d.pw, nil
	}
	if err := playwright.Install(&playwright.RunOptions{SkipInstallBrowsers: true}); err != nil {
		return nil, fmt.Errorf("playwright driver install: %w", err)
	}
	pw, err := playwright.Run()
	if err != nil {
		return nil, fmt.Errorf("playwright driver start: %w", err)
	}
	d.pw = pw
	return pw, nil
}

// stop must run after every engine using this driver has been closed.
func (d *pwDriver) stop() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pw != nil {
		_ = d.pw.Stop()
		d.pw = nil
	}
}

// pwAttach describes one engine attachment.
type pwAttach struct {
	Endpoint         string // ws(s):// or http(s):// origin/member path (empty for host mode)
	Token            string
	LaunchPath       string // host mode: Chrome executable
	Width, Height    int
	SelfHosted       bool // managed or LAN browserless
	box              *secretbox.Box
	scope            string
	StorageStatePath string // optional Playwright storage state (Profile persistence)
}

// PlaywrightEngine implements Engine over a Playwright browser.
type PlaywrightEngine struct {
	private       atomic.Bool
	latest        *pendingDownload
	driver        *pwDriver
	browser       playwright.Browser
	bctx          playwright.BrowserContext
	page          playwright.Page
	pageGone      atomic.Bool
	pages         []playwright.Page
	tabRevision   uint64
	status        map[playwright.Page]int
	savePending   atomic.Bool
	saveMu        sync.Mutex
	profileClosed bool
	width         int
	height        int
	box           *secretbox.Box
	scope         string
	saveFailed    atomic.Bool

	storageStatePath string
	mu               sync.Mutex
}

var _ Engine = (*PlaywrightEngine)(nil)

func newPlaywrightEngine(ctx context.Context, d *pwDriver, att pwAttach) (*PlaywrightEngine, error) {
	// Some CDP servers accept the connection but never acknowledge the
	// initial context/page. Only retry initialization, never user actions.
	for attempt := 0; ; attempt++ {
		e, err := attachPlaywright(ctx, d, att)
		if err != context.DeadlineExceeded || ctx.Err() != nil || attempt > 0 {
			return e, err
		}
	}
}

func attachPlaywright(ctx context.Context, d *pwDriver, att pwAttach) (*PlaywrightEngine, error) {
	pw, err := d.get()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if att.Width <= 0 {
		att.Width = 1280
	}
	if att.Height <= 0 {
		att.Height = 800
	}
	var browser playwright.Browser
	if strings.TrimSpace(att.LaunchPath) != "" {
		headless := true
		browser, err = pw.Chromium.Launch(playwright.BrowserTypeLaunchOptions{
			ExecutablePath: playwright.String(att.LaunchPath),
			Headless:       &headless,
			Timeout:        playwright.Float(timeoutMS(ctx, 30*time.Second)),
			Args: []string{
				fmt.Sprintf("--window-size=%d,%d", att.Width, att.Height),
				"--hide-scrollbars", "--mute-audio", "--disable-dev-shm-usage",
			},
		})
		if err != nil {
			return nil, fmt.Errorf("launch host chrome: %w", err)
		}
	} else {
		browser, err = connectCandidate(ctx, pw, att.Endpoint, att.Token, att.SelfHosted)
		if err != nil {
			return nil, fmt.Errorf("cdp attach: %w", err)
		}
	}
	ctxOpts := playwright.BrowserNewContextOptions{
		Viewport:  &playwright.Size{Width: att.Width, Height: att.Height},
		UserAgent: playwright.String(desktopChromeUA),
	}
	ctxOpts.StorageState, err = att.loadState()
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Playwright exposes no timeout on NewContext, AddInitScript or NewPage.
	// Keep a blocked connection off the caller's goroutine and discard it
	// when its budget expires, even if Close itself takes time.
	type attachedPage struct {
		context playwright.BrowserContext
		page    playwright.Page
		err     error
	}
	ready := make(chan attachedPage, 1)
	go func() {
		bctx, err := browser.NewContext(ctxOpts)
		if err == nil {
			err = bctx.AddInitScript(playwright.Script{Content: playwright.String(stealthInitJS)})
		}
		var page playwright.Page
		if err == nil {
			page, err = bctx.NewPage()
		}
		ready <- attachedPage{bctx, page, err}
	}()
	attachCtx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var bctx playwright.BrowserContext
	var page playwright.Page
	select {
	case a := <-ready:
		if a.err != nil {
			_ = browser.Close()
			return nil, fmt.Errorf("initialize browser context: %w", a.err)
		}
		bctx, page = a.context, a.page
	case <-attachCtx.Done():
		go func() { _ = browser.Close() }()
		return nil, attachCtx.Err()
	}
	e := &PlaywrightEngine{
		driver: d, browser: browser, bctx: bctx, page: page,
		width: att.Width, height: att.Height,
		storageStatePath: strings.TrimSpace(att.StorageStatePath), box: att.box, scope: att.scope,
	}
	e.status = make(map[playwright.Page]int)
	e.track(page)
	bctx.OnPage(e.track)
	return e, nil
}

// Only tabs from our isolated BrowserContext are eligible. Follow an SSO
// popup and return to its opener on close. Never enumerate provider contexts.
func (e *PlaywrightEngine) track(page playwright.Page) {
	e.mu.Lock()
	e.pages = append(e.pages, page)
	e.page = page
	e.tabRevision++
	e.pageGone.Store(false)
	e.mu.Unlock()
	page.OnDownload(e.noteDownload)
	page.OnResponse(func(r playwright.Response) {
		if r.Request().IsNavigationRequest() && r.Request().Frame() == page.MainFrame() {
			e.mu.Lock()
			e.status[page] = r.Status()
			e.mu.Unlock()
		}
	})
	lost := func(p playwright.Page) {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.status, p)
		for i, tab := range e.pages {
			if p == tab {
				e.pages = append(e.pages[:i], e.pages[i+1:]...)
				break
			}
		}
		if e.page == p {
			e.tabRevision++
			if len(e.pages) == 0 {
				e.pageGone.Store(true)
			} else {
				e.page = e.pages[len(e.pages)-1]
			}
		}
	}
	page.OnClose(lost)
	page.OnCrash(lost)
	page.OnLoad(func(playwright.Page) { e.saveSoon() })
}
func (e *PlaywrightEngine) active() playwright.Page { e.mu.Lock(); defer e.mu.Unlock(); return e.page }
func (e *PlaywrightEngine) tabInfo() (int, int, uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, p := range e.pages {
		if p == e.page {
			return i + 1, len(e.pages), e.tabRevision
		}
	}
	return 0, 0, e.tabRevision
}

func (e *PlaywrightEngine) NextTab() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.pages) < 2 {
		return ErrPageChanged
	}
	for i, p := range e.pages {
		if p == e.page {
			e.page = e.pages[(i+1)%len(e.pages)]
			e.tabRevision++
			return nil
		}
	}
	return ErrPageChanged
}

// cdpPathCache remembers the working ws path per endpoint origin.
var cdpPathCache sync.Map // string -> string

// connectCandidate connects over CDP, trying candidate paths in order. A
// cached path is trusted first, but a failure evicts the entry and falls back
// to the full sweep so a stale cache cannot poison the process for good.
func connectCandidate(ctx context.Context, pw *playwright.Playwright, endpoint, token string, selfHosted bool) (playwright.Browser, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("cdp endpoint is required")
	}
	cacheKey := strings.TrimRight(endpoint, "/")
	paths := candidatePaths(endpointPathOf(endpoint))
	if v, ok := cdpPathCache.Load(cacheKey); ok {
		for i, p := range paths {
			if p == v {
				paths[0], paths[i] = p, paths[0]
				break
			}
		}
	}
	var lastErr error
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		wsURL, err := buildWSURL(endpoint, p, token)
		if err != nil {
			return nil, err
		}
		dial := func(endpoint string) (playwright.Browser, error) {
			return pw.Chromium.ConnectOverCDP(endpoint, playwright.BrowserTypeConnectOverCDPOptions{
				Timeout: playwright.Float(timeoutMS(ctx, 30*time.Second)),
			})
		}
		target := wsURL
		if selfHosted {
			target = browserlessSessionURL(wsURL)
		}
		b, err := dial(target)
		// Older providers and gateways can reject an unknown parameter or
		// a duration above their limit. Retry only a rejected handshake.
		if err != nil && target != wsURL && ctx.Err() == nil && strings.Contains(err.Error(), " 400") {
			b, err = dial(wsURL)
		}
		if err == nil {
			cdpPathCache.Store(cacheKey, p)
			return b, nil
		}
		cdpPathCache.CompareAndDelete(cacheKey, p)
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no candidate path connected")
	}
	return nil, lastErr
}

func (e *PlaywrightEngine) Navigate(ctx context.Context, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := e.active().Goto(strings.TrimSpace(target), playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   playwright.Float(timeoutMS(ctx, pwNavTimeout)),
	}); err != nil {
		return err
	}
	e.saveSoon()
	return nil
}

func (e *PlaywrightEngine) IsConnected() bool {
	return e != nil && e.browser != nil && !e.pageGone.Load() && e.browser.IsConnected()
}

// Playwright tracks frame navigations locally, including redirects and clicks
// during human takeover. Reading the current URL costs no CDP round trip.
func (e *PlaywrightEngine) URL() string {
	return e.active().URL()
}

func (e *PlaywrightEngine) Title(ctx context.Context) (string, error) {
	_ = ctx
	return e.active().Title()
}

// Each snapshot gets a fresh allocation prefix, including after a reconnect.
// Controls that survive a DOM change keep their existing ref.
var snapshotSequence atomic.Uint64

func (e *PlaywrightEngine) Snapshot(ctx context.Context) (Snapshot, error) {
	page := e.active()
	var raw any
	var err error
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		raw, err = page.Evaluate(snapshotJS, map[string]any{
			"prefix": fmt.Sprintf("e%d_", snapshotSequence.Add(1)),
			"settle": timeoutMS(ctx, 500*time.Millisecond),
		})
		if err == nil {
			break
		}
		// Only repeat the read, never an action that may have been dispatched.
		if attempt >= 2 || !strings.Contains(err.Error(), "Execution context was destroyed") {
			return Snapshot{}, err
		}
		select {
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-time.After(60 * time.Millisecond):
		}
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return Snapshot{}, err
	}
	var result Snapshot
	if err := json.Unmarshal(body, &result); err != nil {
		return Snapshot{}, err
	}
	out := result
	out.URL = page.URL()
	out.Download = nil
	e.mu.Lock()
	out.HTTPStatus = e.status[page]
	if !e.private.Load() && e.latest != nil && e.latest.source.Page() == page {
		info := e.latest.info
		out.Download = &info
	}
	e.mu.Unlock()
	if page != e.active() {
		return Snapshot{}, ErrPageChanged
	}
	// A password or challenge in a visible embedded frame makes the entire
	// preview private. Never copy text from a third-party frame.
	for _, frame := range page.Frames() {
		if frame == page.MainFrame() || frame.IsDetached() {
			continue
		}
		el, er := frame.FrameElement()
		if er != nil {
			continue
		}
		visible, er := el.IsVisible()
		_ = el.Dispose()
		if er != nil || !visible {
			continue
		}
		reason, er := frame.Evaluate(snapshotJS, map[string]any{"classifyOnly": true, "settle": 0})
		if er != nil && !frame.IsDetached() {
			return Snapshot{}, ErrPageChanged
		}
		if r, ok := reason.(string); ok && r != "" {
			out.NeedsUser = r
			break
		}
	}
	if out.HTTPStatus == 401 && out.NeedsUser == "" {
		out.NeedsUser = "login"
	}
	if out.HTTPStatus == 403 && out.NeedsUser == "" {
		out.NeedsUser = "denied"
	}
	out.URL = PublicURL(out.URL)
	if out.NeedsUser != "" {
		return Snapshot{URL: out.URL, NeedsUser: out.NeedsUser, HTTPStatus: out.HTTPStatus}, nil
	}
	for i := range out.Nodes {
		out.Nodes[i].Name = safeText(out.Nodes[i].Name)
		out.Nodes[i].Href = PublicURL(out.Nodes[i].Href)
		out.Nodes[i].Value = ""
	}
	e.saveSoon()
	e.mu.Lock()
	out.Width = e.width
	out.Height = e.height
	e.mu.Unlock()
	out.Title = safeText(out.Title)
	out.VisibleText = safeText(out.VisibleText)
	out.Text = snapshotText(out, out.VisibleText)
	return out, nil
}

func (e *PlaywrightEngine) actionLocator(ctx context.Context, ref string) (playwright.Locator, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("ref is required")
	}
	page := e.active()
	ok, err := page.Evaluate(`ref => window.__rpSnapshot?.resolve(ref) === true`, ref)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ok != true {
		return nil, fmt.Errorf("%s: stale or ambiguous ref, call browser_snapshot and choose the current target", ref)
	}
	return page.Locator(fmt.Sprintf(`[data-rp-ref=%q]`, ref)), nil
}

func (e *PlaywrightEngine) Hover(ctx context.Context, ref string) error {
	loc, err := e.actionLocator(ctx, ref)
	if err != nil {
		return err
	}
	return loc.Hover(playwright.LocatorHoverOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))})
}

func (e *PlaywrightEngine) Click(ctx context.Context, ref string) error {
	loc, err := e.actionLocator(ctx, ref)
	if err != nil {
		return err
	}
	if err := loc.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))}); err != nil {
		return err
	}
	e.saveSoon()
	return nil
}

func (e *PlaywrightEngine) Type(ctx context.Context, ref, text string, submit bool) error {
	loc, err := e.actionLocator(ctx, ref)
	if err != nil {
		return err
	}
	if err := loc.Fill(text, playwright.LocatorFillOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))}); err != nil {
		return err
	}
	if submit {
		loc, err = e.actionLocator(ctx, ref)
		if err != nil {
			return fmt.Errorf("filled, Enter not sent: %w", err)
		}
		if err := loc.Press("Enter", playwright.LocatorPressOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))}); err != nil {
			return err
		}
	}
	e.saveSoon()
	return nil
}

func (e *PlaywrightEngine) Press(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.active().Keyboard().Press(normalizeKey(key)); err != nil {
		return err
	}
	e.saveSoon()
	return nil
}

func (e *PlaywrightEngine) Screenshot(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.active().Screenshot(playwright.PageScreenshotOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))})
}

func (e *PlaywrightEngine) SetViewport(ctx context.Context, width, height int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("invalid viewport %dx%d", width, height)
	}
	if err := e.active().SetViewportSize(width, height); err != nil {
		return err
	}
	e.mu.Lock()
	e.width, e.height = width, height
	e.mu.Unlock()
	return nil
}

func (e *PlaywrightEngine) Evaluate(ctx context.Context, expression string) (json.RawMessage, error) {
	_ = ctx
	v, err := e.active().Evaluate(expression)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func (e *PlaywrightEngine) InputClick(ctx context.Context, x, y float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer e.saveSoon()
	return e.active().Mouse().Click(x, y)
}

func (e *PlaywrightEngine) InputMove(ctx context.Context, x, y float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.active().Mouse().Move(x, y)
}

// InputWheel moves the pointer to (x,y) first: Playwright's Wheel has no
// coordinates, so the wheel event lands wherever the pointer last was.
func (e *PlaywrightEngine) InputWheel(ctx context.Context, x, y, deltaX, deltaY float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	page := e.active()
	if err := page.Mouse().Move(x, y); err != nil {
		return err
	}
	return page.Mouse().Wheel(deltaX, deltaY)
}

func (e *PlaywrightEngine) InputType(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer e.saveSoon()
	return e.active().Keyboard().Type(text)
}

func (e *PlaywrightEngine) InputKey(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer e.saveSoon()
	return e.active().Keyboard().Press(normalizeKey(key))
}

func (e *PlaywrightEngine) Close() error {
	e.saveProfile(true)

	if e.bctx != nil {
		_ = e.bctx.Close()
	}
	if e.browser != nil {
		return e.browser.Close()
	}
	return nil
}

// SetUpload only accepts the bytes the signed-in user picked in the private
// panel. Never accept host paths, cross-origin frames or ambiguous selectors.
func (e *PlaywrightEngine) SetUpload(ctx context.Context, target, name, mime string, data []byte) error {
	page := e.active()
	if !e.private.Load() || !strings.HasPrefix(target, "https://") || PublicURL(page.URL()) != target {
		return ErrPageChanged
	}
	input, err := page.QuerySelectorAll("input[type=file]:visible:enabled")
	if err != nil || len(input) != 1 {
		return ErrPageChanged
	}
	defer input[0].Dispose()
	ok, err := input[0].Evaluate(`el => !el.form || new URL(el.form.action || location.href).origin===location.origin`, nil)
	if err != nil || ok != true || e.active() != page || PublicURL(page.URL()) != target {
		return ErrPageChanged
	}
	return input[0].SetInputFiles([]playwright.InputFile{{Name: name, MimeType: mime, Buffer: data}}, playwright.ElementHandleSetInputFilesOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))})
}

// InputButton relays a physical pointer gesture during human takeover.
func (e *PlaywrightEngine) InputButton(ctx context.Context, x, y float64, down bool) error {
	if !e.private.Load() || ctx.Err() != nil {
		return ErrPageChanged
	}
	mouse := e.active().Mouse()
	if err := mouse.Move(x, y); err != nil {
		return err
	}
	if down {
		return mouse.Down()
	}
	return mouse.Up()
}
