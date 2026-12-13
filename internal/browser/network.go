package browser

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Keep at most one restricted page per session. Never turn off interception
// on a live page. A different assistant, chat or allowlist gets a clean context.
type restrictedSession struct {
	Session
	sessionID string
	profile   *policy.Profile
}

func sameNetwork(a, b *policy.Profile) bool {
	return a != nil && b != nil && a.AssistantID == b.AssistantID &&
		a.NetworkTier == b.NetworkTier && slices.Equal(a.NetworkAllowlist, b.NetworkAllowlist)
}

// EnsureAgent selects the target for the current authorization. A human viewing
// or taking over an active restricted page keeps its original network boundary.
func (h *Hub) EnsureAgent(ctx context.Context, id, sessionID string) (*Session, error) {
	p := policy.FromContext(ctx)
	if p != nil && p.NetworkTier != policy.NetworkAll && p.NetworkTier != policy.NetworkDevSites {
		return nil, policy.Denied{Decision: policy.Decision{Dimension: "network", Target: "browser", Reason: "browser network disabled"}}
	}
	base, err := h.ensureBase(ctx, id)
	if err != nil {
		return nil, err
	}
	base.mu.Lock()
	defer base.mu.Unlock()
	if base.closed {
		return nil, fmt.Errorf("browser closed")
	}
	if active := base.restricted; active != nil {
		if p == nil || (active.sessionID == sessionID && sameNetwork(active.profile, p)) {
			return &active.Session, nil
		}
		active.close()
		base.restricted = nil
	}
	if p == nil || p.NetworkTier == policy.NetworkAll {
		return base, nil
	}
	eng, ok := base.Engine.(*chromeEngine)
	if !ok {
		return nil, fmt.Errorf("browser provider cannot enforce network policy")
	}
	// Don't retain request-scoped resources such as the Git credential callback.
	profile := &policy.Profile{
		AssistantID: p.AssistantID, NetworkTier: p.NetworkTier,
		NetworkAllowlist: slices.Clone(p.NetworkAllowlist),
	}
	child, err := eng.newRestrictedEngine(ctx, profile)
	if err != nil {
		return nil, fmt.Errorf("enabling browser network policy: %w", err)
	}
	base.restricted = &restrictedSession{
		Session:   Session{SandboxID: id, Engine: child, Width: child.width, Height: child.height},
		sessionID: sessionID, profile: profile,
	}
	return &base.restricted.Session, nil
}

func checkBrowserURL(p *policy.Profile, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return policy.Denied{Decision: policy.Decision{Dimension: "network", Target: "browser", Reason: "expected an HTTP(S) URL without credentials"}}
	}
	if d := policy.CheckNetwork(p, raw); !d.Allowed {
		return policy.Denied{Decision: d}
	}
	return nil
}

var proxyDomain = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*$`)

// Chrome's proxy setting also covers other targets in this browser context,
// e.g. popups and workers outside the main page's Fetch session. Disable the
// implicit loopback bypass. Only emit literal host names, never proxy syntax
// supplied by a user. Port zero cannot have a listening proxy.
func proxyBypassList(p *policy.Profile) string {
	rules := []string{"<-loopback>"}
	for _, hosts := range [][]string{policy.DevSites, p.NetworkAllowlist} {
		for _, host := range hosts {
			host = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "*.")
			if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
				if addr.Is6() {
					host = "[" + host + "]"
				}
				rules = append(rules, host)
			} else if proxyDomain.MatchString(host) {
				rules = append(rules, host, "*."+host)
			}
		}
	}
	return strings.Join(rules, ";")
}

func (e *chromeEngine) newRestrictedEngine(req context.Context, p *policy.Profile) (*chromeEngine, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return nil, fmt.Errorf("browser closed")
	}
	connect, cancel := context.WithTimeout(req, cdpConnectTimeout)
	defer cancel()
	return newIsolatedEngine(connect, e.ctx, e.width, e.height, p)
}

// Each connection to shared Chrome needs a fresh browser context, even for
// unrestricted sessions. A new tab alone would share cookies and storage.
func newIsolatedEngine(connect, parent context.Context, width, height int, p *policy.Profile) (*chromeEngine, error) {
	lifetime, abort := context.WithCancel(parent)
	stop := context.AfterFunc(connect, abort)
	defer stop()
	browser := cdp.WithExecutor(lifetime, chromedp.FromContext(parent).Browser)
	create := target.CreateBrowserContext().WithDisposeOnDetach(true)
	if p != nil {
		create = create.WithProxyServer("http://127.0.0.1:0").WithProxyBypassList(proxyBypassList(p))
	}
	id, err := create.Do(browser)
	if err != nil {
		abort()
		return nil, err
	}
	dispose := func() {
		defer abort()
		cleanup, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		_ = target.DisposeBrowserContext(id).Do(cdp.WithExecutor(cleanup, chromedp.FromContext(parent).Browser))
	}
	// Chrome needs a window for the first target in a new browser context.
	tab, err := target.CreateTarget("about:blank").WithBrowserContextID(id).WithNewWindow(true).Do(browser)
	if err != nil {
		dispose()
		return nil, err
	}
	ctx, closeTarget := chromedp.NewContext(lifetime, chromedp.WithTargetID(tab))
	cancel := func() {
		closeTarget()
		dispose()
	}
	var actions chromedp.Tasks
	if p != nil {
		// ListenTarget dispatches synchronously. CDP replies have to be sent from
		// another goroutine so the event loop can continue processing responses.
		chromedp.ListenTarget(ctx, func(ev any) {
			if req, ok := ev.(*fetch.EventRequestPaused); ok {
				go func() {
					exec := cdp.WithExecutor(ctx, chromedp.FromContext(ctx).Target)
					if req.Request == nil || checkBrowserURL(p, req.Request.URL) != nil {
						_ = fetch.FailRequest(req.RequestID, network.ErrorReasonBlockedByClient).Do(exec)
						return
					}
					_ = fetch.ContinueRequest(req.RequestID).Do(exec)
				}()
			}
		})
		actions = append(actions, network.SetBypassServiceWorker(true), network.SetCacheDisabled(true), fetch.Enable())
	}
	actions = append(actions,
		emulation.SetDeviceMetricsOverride(int64(width), int64(height), 1, false),
		emulation.SetUserAgentOverride(desktopChromeUA),
		stealthInitAction(),
	)
	if err := chromedp.Run(ctx, actions); err != nil {
		cancel()
		return nil, err
	}
	if !stop() {
		cancel()
		return nil, connect.Err()
	}
	return &chromeEngine{ctx: ctx, cancel: cancel, profile: p, width: width, height: height}, nil
}

// Consult Chrome's main frame rather than the cached URL or page JavaScript.
// A failed redirect can leave an internal error page with the requested URL.
func checkFrame(p *policy.Profile) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		tree, err := page.GetFrameTree().Do(ctx)
		if err != nil {
			return err
		}
		if tree == nil || tree.Frame == nil || tree.Frame.UnreachableURL != "" {
			return fmt.Errorf("browser page is unavailable")
		}
		return checkBrowserURL(p, tree.Frame.URL)
	})
}
