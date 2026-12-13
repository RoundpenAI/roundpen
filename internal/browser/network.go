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

// Keep at most one restricted page per browser slot. Never turn off interception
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
	child, err := eng.newRestrictedEngine(profile)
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

func (e *chromeEngine) newRestrictedEngine(p *policy.Profile) (*chromeEngine, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx == nil {
		return nil, fmt.Errorf("browser closed")
	}
	// Chrome needs a window for the first target in a new browser context.
	browser := cdp.WithExecutor(e.ctx, chromedp.FromContext(e.ctx).Browser)
	id, err := target.CreateBrowserContext().WithDisposeOnDetach(true).
		WithProxyServer("http://127.0.0.1:0").WithProxyBypassList(proxyBypassList(p)).Do(browser)
	if err != nil {
		return nil, err
	}
	dispose := func() {
		cleanup, stop := context.WithTimeout(browser, 2*time.Second)
		defer stop()
		_ = target.DisposeBrowserContext(id).Do(cleanup)
	}
	tab, err := target.CreateTarget("about:blank").WithBrowserContextID(id).WithNewWindow(true).Do(browser)
	if err != nil {
		dispose()
		return nil, err
	}
	ctx, closeTarget := chromedp.NewContext(e.ctx, chromedp.WithTargetID(tab))
	cancel := func() {
		closeTarget()
		dispose()
	}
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
	if err := chromedp.Run(ctx,
		network.SetBypassServiceWorker(true),
		network.SetCacheDisabled(true),
		fetch.Enable(),
		emulation.SetDeviceMetricsOverride(int64(e.width), int64(e.height), 1, false),
		emulation.SetUserAgentOverride(desktopChromeUA),
		stealthInitAction(),
	); err != nil {
		cancel()
		return nil, err
	}
	return &chromeEngine{ctx: ctx, cancel: cancel, profile: p, width: e.width, height: e.height}, nil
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
