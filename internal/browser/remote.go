package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/chromedp/chromedp"
)

// The configured path and query can be part of a provider's signature.
func addCDPToken(u *url.URL, token string) {
	if token == "" {
		return
	}
	if u.RawQuery != "" {
		u.RawQuery += "&"
	}
	u.RawQuery += "token=" + url.QueryEscape(token)
}

// Resolve only HTTP(S) discovery URLs. WebSocket endpoints (including
// Browserless) are already browser-level CDP URLs and must be dialed directly.
func debuggerURL(ctx context.Context, cfg config.CDPConfig) (string, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", errors.New("invalid CDP endpoint")
	}
	addCDPToken(u, cfg.Token)
	switch u.Scheme {
	case "ws", "wss":
		return u.String(), nil
	case "http", "https":
	default:
		return "", errors.New("invalid CDP endpoint scheme")
	}

	if !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/json/version") {
		u = u.JoinPath("json/version")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("invalid CDP discovery URL")
	}
	// The authorized endpoint is fixed. Neither redirects nor a discovery
	// response may forward secrets to another origin or downgrade HTTPS.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("CDP discovery request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CDP discovery returned HTTP %d", resp.StatusCode)
	}
	var version struct {
		URL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&version); err != nil {
		return "", errors.New("invalid CDP discovery response")
	}
	return discoveredURL(u, version.URL, cfg.Token)
}

func discoveredURL(endpoint *url.URL, debugger, token string) (string, error) {
	ws, err := url.Parse(debugger)
	if err != nil || (ws.Scheme != "ws" && ws.Scheme != "wss") || ws.Hostname() == "" || ws.User != nil || ws.Fragment != "" {
		return "", errors.New("invalid CDP debugger URL")
	}
	ws.Host = endpoint.Host
	if endpoint.Scheme == "https" {
		ws.Scheme = "wss"
	}
	if !ws.Query().Has("token") {
		addCDPToken(ws, token)
	}
	return ws.String(), nil
}

func newRemoteEngine(connect context.Context, cfg config.CDPConfig, width, height int) (*chromeEngine, error) {
	endpoint, err := debuggerURL(connect, cfg)
	if err != nil {
		return nil, err
	}
	timeout := cdpConnectTimeout
	if deadline, ok := connect.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if err := connect.Err(); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		return nil, context.DeadlineExceeded
	}
	// The request bounds initial connection only. The page belongs to the Hub
	// and survives individual operations until closed or disconnected.
	allocCtx, allocCancel := chromedp.NewRemoteAllocator(context.Background(), endpoint, chromedp.NoModifyURL)
	root, cancel := chromedp.NewContext(allocCtx, chromedp.WithBrowserOption(chromedp.WithDialTimeout(timeout)))
	cleanup := func() {
		cancel()
		allocCancel()
	}
	stop := context.AfterFunc(connect, allocCancel)
	// Allocate the CDP browser without attaching to any of its existing pages.
	// The isolated context needs an explicit window for its first target.
	_, err = chromedp.Targets(root)
	var eng *chromeEngine
	if err == nil {
		eng, err = newIsolatedEngine(connect, root, width, height, nil)
	}
	if !stop() || err != nil {
		if eng != nil {
			_ = eng.Close()
		}
		cleanup()
		if connect.Err() != nil {
			return nil, connect.Err()
		}
		// chromedp embeds the full WebSocket URL (including secrets) in errors.
		return nil, errors.New("CDP attach failed: check endpoint, token and browser context support")
	}
	eng.alloc = cleanup
	return eng, nil
}
