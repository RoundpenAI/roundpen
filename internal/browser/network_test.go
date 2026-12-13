package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

func TestBrowserURLPolicy(t *testing.T) {
	p := &policy.Profile{NetworkTier: policy.NetworkDevSites, NetworkAllowlist: []string{"*.build.example", "invalid;*", "foo,bar", "<local>"}}
	for _, raw := range []string{"https://github.com", "https://docs.github.com", "http://app.build.example:8000"} {
		if err := checkBrowserURL(p, raw); err != nil {
			t.Fatalf("blocked %s: %v", raw, err)
		}
	}
	for _, raw := range []string{"https://badgithub.com", "https://github.com.example", "https://name@github.com", "file://github.com", "javascript:void(0)", "about:blank", "https://localhost", "https://127.0.0.1"} {
		if err := checkBrowserURL(p, raw); err == nil {
			t.Errorf("allowed %s", raw)
		}
	}
	bypass := proxyBypassList(p)
	if !strings.HasPrefix(bypass, "<-loopback>;") || !strings.Contains(bypass, ";build.example;*.build.example") || strings.Contains(bypass, "invalid") || strings.Contains(bypass, "<local>") || strings.Contains(bypass, "foo") {
		t.Fatalf("unsafe proxy rules %q", bypass)
	}
}

func TestRestrictedBrowserFailsClosed(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.newEngine = func(string, int, int) (Engine, error) { return &fakeEngine{}, nil }
	for _, tier := range []string{policy.NetworkNone, "", "unknown", policy.NetworkDevSites} {
		ctx := policy.WithProfile(t.Context(), &policy.Profile{NetworkTier: tier})
		if _, err := h.EnsureAgent(ctx, "sb", "session"); err == nil {
			t.Fatalf("provider without network interception accepted %q", tier)
		}
	}
	if _, err := h.EnsureAgent(policy.WithProfile(t.Context(), &policy.Profile{NetworkTier: policy.NetworkAll}), "sb", "session"); err != nil {
		t.Fatal(err)
	}
}

func TestRestrictedChromeRequests(t *testing.T) {
	if !ChromeOnPATH() {
		t.Skip("requires local Chromium or CHROME_PATH")
	}
	var blocked, allowed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other := "http://" + strings.Replace(r.Host, "127.0.0.1", "localhost", 1) + "/blocked"
		switch r.URL.Path {
		case "/blocked":
			blocked.Add(1)
		case "/allowed":
			allowed.Add(1)
		case "/redirect":
			http.Redirect(w, r, other, http.StatusFound)
		default:
			fmt.Fprintf(w, `<html><body><a href="%s">outside</a><img src="%s"><img src="/allowed"><script>window.open("%s")</script></body></html>`, other, other, other)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	h := NewHub(t.TempDir(), nil)
	h.newEngine = func(dir string, w, ht int) (Engine, error) { return newChromeEngine(dir, w, ht) }
	defer h.Close()
	base, err := h.Ensure(ctx, "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if err := base.Engine.Navigate(ctx, "data:text/html,<body>private</body>"); err != nil {
		t.Fatal(err)
	}
	p := &policy.Profile{AssistantID: "helper", NetworkTier: policy.NetworkDevSites, NetworkAllowlist: []string{"127.0.0.1"}}
	restricted := policy.WithProfile(ctx, p)
	sess, err := h.EnsureAgent(restricted, "sandbox", "chat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Engine.Snapshot(restricted); err == nil {
		t.Fatal("assistant inherited an unrestricted page")
	}
	if err := sess.Engine.Navigate(restricted, server.URL); err != nil {
		t.Fatal(err)
	}
	snap, err := sess.Engine.Snapshot(restricted)
	if err != nil || len(snap.Nodes) == 0 {
		t.Fatalf("allowed page snapshot: %v, %s", err, snap.Text)
	}
	if allowed.Load() == 0 || blocked.Load() != 0 {
		t.Fatalf("subresources: allowed=%d blocked=%d", allowed.Load(), blocked.Load())
	}
	if active, err := h.Ensure(ctx, "sandbox"); err != nil || active != sess {
		t.Fatalf("takeover did not preserve active target: %v", err)
	}
	if err := sess.Engine.Click(restricted, snap.Nodes[0].Ref); err == nil {
		t.Error("cross-host click succeeded")
	}
	if _, err := sess.Engine.Screenshot(restricted); err == nil {
		t.Error("allowed screenshot of a blocked page")
	}
	if err := sess.Engine.Navigate(restricted, server.URL+"/redirect"); err == nil {
		t.Error("redirect outside allowed hosts succeeded")
	}
	if blocked.Load() != 0 {
		t.Fatalf("disallowed requests reached server: %d", blocked.Load())
	}
	newChat, err := h.EnsureAgent(restricted, "sandbox", "chat-2")
	if err != nil || newChat == sess {
		t.Fatalf("different chat reused restricted target: %v", err)
	}
	if err := sess.Engine.Navigate(restricted, server.URL); err == nil {
		t.Error("old session remained usable")
	}
	p.NetworkAllowlist[0] = "build.example"
	changed, err := h.EnsureAgent(restricted, "sandbox", "chat-2")
	if err != nil || changed == newChat {
		t.Fatalf("allowlist change reused restricted target: %v", err)
	}
	if err := changed.Engine.Navigate(restricted, server.URL); err == nil {
		t.Error("new policy still allowed removed host")
	}
	full := policy.WithProfile(ctx, &policy.Profile{NetworkTier: policy.NetworkAll})
	if active, err := h.EnsureAgent(full, "sandbox", "chat-2"); err != nil || active != base {
		t.Fatalf("unrestricted session missing: %v", err)
	}
}
