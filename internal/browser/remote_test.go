package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/gorilla/websocket"
)

func TestRemoteWebSocketTokenAndRedaction(t *testing.T) {
	const token = "secret +/=?"
	requests := make(chan string, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.RequestURI
		http.Error(w, token, http.StatusUnauthorized)
	}))
	defer s.Close()
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.SetConfig(&config.Config{CDP: config.CDPConfig{
		Endpoint: "ws" + strings.TrimPrefix(s.URL, "http") + "/chrome?z=a%20b&launch=%7B%7D",
		Token:    token,
	}})
	for range 2 {
		_, err := h.Ensure(t.Context(), "a")
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "/chrome") {
			t.Fatalf("expected sanitized WebSocket failure, got %v", err)
		}
		select {
		case got := <-requests:
			if want := "/chrome?z=a%20b&launch=%7B%7D&token=secret+%2B%2F%3D%3F"; got != want {
				t.Fatalf("unexpected request path %q", got)
			}
		default:
			t.Fatal("did not dial the WebSocket endpoint")
		}
	}
}

func TestDiscovery(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/json/version" || r.URL.Query().Get("token") != "secret" {
			t.Error("unexpected discovery request")
		}
		fmt.Fprint(w, `{"webSocketDebuggerUrl":"ws://other.example/devtools/browser/test"}`)
	}))
	defer s.Close()
	got, err := debuggerURL(t.Context(), config.CDPConfig{Endpoint: s.URL + "/prefix", Token: "secret"})
	want := "ws" + strings.TrimPrefix(s.URL, "http") + "/devtools/browser/test?token=secret"
	if err != nil || got != want {
		t.Fatalf("unexpected debugger URL %q, %v", got, err)
	}
	got, err = discoveredURL(&url.URL{Scheme: "https", Host: "cdp.example:9443"}, "ws://127.0.0.1:9222/devtools/browser/abc", "key")
	if err != nil || got != "wss://cdp.example:9443/devtools/browser/abc?token=key" {
		t.Fatalf("HTTPS discovery did not retain its secure origin: %q, %v", got, err)
	}
}

func TestDiscoveryRejectsRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/redirect?token=secret", http.StatusFound)
	}))
	defer s.Close()
	_, err := debuggerURL(t.Context(), config.CDPConfig{Endpoint: s.URL, Token: "secret"})
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("redirect accepted or leaked a secret: %v", err)
	}
}

func TestDiscoveryCancellation(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer s.Close()
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.SetConfig(&config.Config{CDP: config.CDPConfig{Endpoint: s.URL, Token: "secret"}})
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := h.Ensure(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a deadline, got %v", err)
	}
}

func TestStalledRemoteBrowser(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer s.Close()
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.SetConfig(&config.Config{CDP: config.CDPConfig{Endpoint: "ws" + strings.TrimPrefix(s.URL, "http")}})
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := h.Ensure(ctx, "stalled")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("did not respect connection deadline: %v", err)
	}
}

// Expose a real local Chrome through a token-protected WebSocket endpoint.
// The test can terminate a single client without shutting down Chrome.
func browserService(t *testing.T, host string) (config.CDPConfig, <-chan net.Conn) {
	t.Helper()
	ws, err := debuggerURL(t.Context(), config.CDPConfig{Endpoint: "http://" + host})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(ws)
	if err != nil {
		t.Fatal(err)
	}
	u.Scheme = "http"
	proxy := httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		*r.Out.URL = *u
		r.Out.Host = u.Host
	}}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chrome" || r.URL.Query().Get("token") != "key" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	clients := make(chan net.Conn, 4)
	s.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateHijacked {
			clients <- conn
		}
	}
	s.Start()
	t.Cleanup(s.Close)
	return config.CDPConfig{Endpoint: "ws" + strings.TrimPrefix(s.URL, "http") + "/chrome", Token: "key"}, clients
}

func TestRemoteChromeIsolation(t *testing.T) {
	if !ChromeOnPATH() {
		t.Skip("requires local Chromium or CHROME_PATH")
	}
	dir := t.TempDir()
	chrome, err := newChromeEngine(dir, 1280, 800)
	if err != nil {
		t.Fatal(err)
	}
	defer chrome.Close()
	active, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1:" + strings.SplitN(string(active), "\n", 2)[0]
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	cfg, clients := browserService(t, host)
	h.SetConfig(&config.Config{CDP: cfg})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<html><body>Test</body></html>")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	open := func(id string) *Session {
		t.Helper()
		req, end := context.WithCancel(ctx)
		sess, err := h.Ensure(req, AgentBrowserID(id))
		end()
		if err != nil {
			t.Fatal(err)
		}
		if err := sess.Engine.Navigate(ctx, server.URL); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	check := func(sess *Session, js, want string) {
		t.Helper()
		result, err := sess.Engine.Evaluate(ctx, js)
		if err != nil || string(result) != want {
			t.Fatalf("%s: got %s, %v; want %s", js, result, err, want)
		}
	}
	const read = `[document.cookie, localStorage.getItem("value")]`
	first := open("first")
	check(first, `document.cookie = "id=first"; localStorage.setItem("value", "one"); true`, "true")
	second := open("second")
	check(second, read, `["",null]`)
	check(first, read, `["id=first","one"]`)
	h.CloseSandbox(first.SandboxID)
	check(second, read, `["",null]`)
	select {
	case <-clients: // first session
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case conn := <-clients:
		_ = conn.Close()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-second.lost:
	case <-time.After(3 * time.Second):
		t.Fatal("did not observe disconnect")
	}
	if h.StatusEx(second.SandboxID).Attached {
		t.Fatal("disconnected session still attached")
	}
	next := open("second")
	if next == second {
		t.Fatal("reused disconnected session")
	}
	p := &policy.Profile{AssistantID: "helper", NetworkTier: policy.NetworkDevSites, NetworkAllowlist: []string{"127.0.0.1"}}
	restricted := policy.WithProfile(ctx, p)
	child, err := h.EnsureAgent(restricted, next.SandboxID, "second")
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Engine.Navigate(restricted, server.URL); err != nil {
		t.Fatal(err)
	}
	if err := child.Engine.Navigate(restricted, "http://localhost/"); err == nil {
		t.Fatal("allowed cross-host navigation")
	}
}
