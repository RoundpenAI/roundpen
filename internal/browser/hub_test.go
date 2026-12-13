package browser

import (
	"context"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/config"
)

func TestHubNoImplicitBrowser(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	h.SetConfig(&config.Config{CDP: config.CDPConfig{Provider: "docker"}})
	if h.Configured() || h.Provider() != config.CDPProviderUnconfigured {
		t.Fatal("missing endpoint treated as configured")
	}
	if _, err := h.Ensure(t.Context(), "id"); err == nil {
		t.Fatal("unexpected implicit browser")
	}
}

func TestAgentBrowserID(t *testing.T) {
	if got := AgentBrowserID(" "); got != "" {
		t.Fatalf("unexpected shared browser key %q", got)
	}
	if got := AgentBrowserID("abc"); got != "sysagent-abc" {
		t.Fatalf("got %q", got)
	}
	if got := AgentBrowserID("sysagent-abc"); got != "sysagent-abc" {
		t.Fatalf("got %q", got)
	}
}

func TestHubTakeover(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	eng := &fakeEngine{}
	h.newEngine = func(string, int, int) (Engine, error) { return eng, nil }
	id := AgentBrowserID("s1")
	if _, err := h.Ensure(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if h.Takeover(id) {
		t.Fatal("expected no takeover")
	}
	if err := h.SetTakeover(id, true); err != nil {
		t.Fatal(err)
	}
	st := h.StatusEx(id)
	if !st.Takeover || !st.Attached {
		t.Fatalf("status %#v", st)
	}
	if err := h.SetTakeover(id, false); err != nil {
		t.Fatal(err)
	}
	if h.Takeover(id) {
		t.Fatal("expected takeover cleared")
	}
}

func TestHubReload(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.newEngine = func(string, int, int) (Engine, error) { return &fakeEngine{}, nil }
	cfg := &config.Config{CDP: config.CDPConfig{Endpoint: "ws://browserless:3000", Token: "first"}}
	h.SetConfig(cfg)
	if !h.Configured() || h.Provider() != "remote" {
		t.Fatal("auto did not select remote endpoint")
	}
	sess, err := h.Ensure(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	h.SetConfig(cfg)
	if sess.closed {
		t.Fatal("unchanged config closed the session")
	}
	cfg.CDP.Token = "second"
	h.SetConfig(cfg)
	if !sess.closed || h.StatusEx("a").Attached {
		t.Fatal("token rotation did not disconnect old session")
	}
	cfg.CDP.Endpoint = ""
	if !h.Configured() {
		t.Fatal("hub retained caller's mutable configuration")
	}
	h.SetConfig(cfg)
	if h.Configured() {
		t.Fatal("browser not disabled")
	}
}

func TestHubReloadDuringAttach(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	started := make(chan struct{})
	release := make(chan struct{})
	h.newEngine = func(string, int, int) (Engine, error) {
		close(started)
		<-release
		return &fakeEngine{}, nil
	}
	done := make(chan error)
	go func() {
		_, err := h.Ensure(t.Context(), "a")
		done <- err
	}()
	<-started
	h.SetConfig(&config.Config{CDP: config.CDPConfig{Endpoint: "ws://new"}})
	close(release)
	if err := <-done; err != context.Canceled || h.StatusEx("a").Attached {
		t.Fatalf("previous session was installed: %v", err)
	}
}
