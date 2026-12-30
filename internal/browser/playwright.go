// internal/browser/playwright.go
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mxschmitt/playwright-go"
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
	SelfHosted       bool   // managed or LAN browserless
	StorageStatePath string // optional Playwright storage state (Profile persistence)
}

// PlaywrightEngine implements Engine over a Playwright browser.
type PlaywrightEngine struct {
	driver           *pwDriver
	browser          playwright.Browser
	bctx             playwright.BrowserContext
	page             playwright.Page
	pageGone         atomic.Bool
	savePending      atomic.Bool
	saveMu           sync.Mutex
	profileClosed    bool
	width            int
	height           int
	storageStatePath string
	mu               sync.Mutex
}

var _ Engine = (*PlaywrightEngine)(nil)

func newPlaywrightEngine(ctx context.Context, d *pwDriver, att pwAttach) (*PlaywrightEngine, error) {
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
	if path := strings.TrimSpace(att.StorageStatePath); path != "" {
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Size() > 0 {
			ctxOpts.StorageStatePath = playwright.String(path)
		}
	}
	bctx, err := browser.NewContext(ctxOpts)
	if err != nil {
		_ = browser.Close()
		return nil, fmt.Errorf("browser context: %w", err)
	}
	if err := bctx.AddInitScript(playwright.Script{Content: playwright.String(stealthInitJS)}); err != nil {
		_ = bctx.Close()
		_ = browser.Close()
		return nil, fmt.Errorf("stealth init script: %w", err)
	}
	page, err := bctx.NewPage()
	if err != nil {
		_ = bctx.Close()
		_ = browser.Close()
		return nil, fmt.Errorf("new page: %w", err)
	}
	e := &PlaywrightEngine{
		driver: d, browser: browser, bctx: bctx, page: page,
		width: att.Width, height: att.Height,
		storageStatePath: strings.TrimSpace(att.StorageStatePath),
	}
	page.OnClose(func(playwright.Page) { e.pageGone.Store(true) })
	page.OnCrash(func(playwright.Page) { e.pageGone.Store(true) })
	page.OnLoad(func(playwright.Page) { e.saveSoon() })
	return e, nil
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
	if _, err := e.page.Goto(strings.TrimSpace(target), playwright.PageGotoOptions{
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
	return e.page.URL()
}

func (e *PlaywrightEngine) Title(ctx context.Context) (string, error) {
	_ = ctx
	return e.page.Title()
}

// Each snapshot gets a fresh allocation prefix, including after a reconnect.
// Controls that survive a DOM change keep their existing ref.
var snapshotSequence atomic.Uint64

func (e *PlaywrightEngine) Snapshot(ctx context.Context) (Snapshot, error) {
	var raw any
	var err error
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		raw, err = e.page.Evaluate(snapshotJS, map[string]any{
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
	var result struct {
		Snapshot
		VisibleText string `json:"visibleText"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return Snapshot{}, err
	}
	out := result.Snapshot
	e.saveSoon()
	e.mu.Lock()
	out.Width = e.width
	out.Height = e.height
	e.mu.Unlock()
	out.Text = snapshotText(out, result.VisibleText)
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
	ok, err := e.page.Evaluate(`ref => window.__rpSnapshot?.resolve(ref) === true`, ref)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ok != true {
		return nil, fmt.Errorf("%s: stale or ambiguous ref, call browser_snapshot and choose the current target", ref)
	}
	return e.page.Locator(fmt.Sprintf(`[data-rp-ref=%q]`, ref)), nil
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
	if err := e.page.Keyboard().Press(normalizeKey(key)); err != nil {
		return err
	}
	e.saveSoon()
	return nil
}

func (e *PlaywrightEngine) Screenshot(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.page.Screenshot(playwright.PageScreenshotOptions{Timeout: playwright.Float(timeoutMS(ctx, pwActionTimeout))})
}

func (e *PlaywrightEngine) SetViewport(ctx context.Context, width, height int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if width <= 0 || height <= 0 {
		return fmt.Errorf("invalid viewport %dx%d", width, height)
	}
	if err := e.page.SetViewportSize(width, height); err != nil {
		return err
	}
	e.mu.Lock()
	e.width, e.height = width, height
	e.mu.Unlock()
	return nil
}

func (e *PlaywrightEngine) Evaluate(ctx context.Context, expression string) (json.RawMessage, error) {
	_ = ctx
	v, err := e.page.Evaluate(expression)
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
	return e.page.Mouse().Click(x, y)
}

func (e *PlaywrightEngine) InputMove(ctx context.Context, x, y float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.page.Mouse().Move(x, y)
}

// InputWheel moves the pointer to (x,y) first: Playwright's Wheel has no
// coordinates, so the wheel event lands wherever the pointer last was.
func (e *PlaywrightEngine) InputWheel(ctx context.Context, x, y, deltaX, deltaY float64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.page.Mouse().Move(x, y); err != nil {
		return err
	}
	return e.page.Mouse().Wheel(deltaX, deltaY)
}

func (e *PlaywrightEngine) InputType(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer e.saveSoon()
	return e.page.Keyboard().Type(text)
}

func (e *PlaywrightEngine) InputKey(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer e.saveSoon()
	return e.page.Keyboard().Press(normalizeKey(key))
}

func (e *PlaywrightEngine) Close() error {
	e.saveProfile(true)
	if e.page != nil {
		_ = e.page.Close()
	}
	if e.bctx != nil {
		_ = e.bctx.Close()
	}
	if e.browser != nil {
		return e.browser.Close()
	}
	return nil
}
