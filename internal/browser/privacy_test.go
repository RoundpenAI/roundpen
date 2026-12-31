package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
)

func TestPrivateLeaseAndRawAPIs(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.newEngine = func(string, int, int) (Engine, error) { return newDroppableEngine(), nil }
	ctx := t.Context()
	src := Source{Provider: "host"}
	profile := ScopedProfile(h.ProfileRoot(), "user", "assistant", "", src)
	s, err := h.Claim(ctx, "x", "one", src, profile)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Engine.Navigate(ctx, "https://example.test/account?token=secret")
	if _, err = h.Claim(ctx, "x", "two", src, profile); err != ErrBusy {
		t.Fatal("another session displaced a running task")
	}
	st := h.AgentStatus("x", "one")
	if strings.Contains(st.URL, "secret") {
		t.Fatal("status exposed query")
	}
	if _, err = h.SetAgentTakeover(ctx, "x", "one", st.PageID, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err = h.EnsureAgent(ctx, "x", "one", false); err != ErrTakeover {
		t.Fatal("private snapshot accessible")
	}
	mux := http.NewServeMux()
	(&Handler{Hub: h, Sandboxes: &stubView{sb: &sandbox.Sandbox{ID: "x", Category: "Browser", Status: sandbox.StatusRunning}}}).Mount(mux)
	for _, path := range []string{"mcp", "snapshot", "screenshot", "evaluate", "click", "close"} {
		method := "POST"
		if path == "screenshot" {
			method = "GET"
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(method, "/v1/browser/"+path, nil))
		if res.Code != 409 {
			t.Fatalf("raw %s returned %d", path, res.Code)
		}
	}
	if _, err = h.SetAgentTakeover(ctx, "x", "one", st.PageID, false, false); err != nil {
		t.Fatal(err)
	}
	h.ReleaseAgent("one")
	next, err := h.Claim(ctx, "x", "two", src, profile)
	if err != nil || next == s || next.Engine.URL() != "" {
		t.Fatal("chat inherited a live page")
	}
}

func TestProfileIsolationAndLegacyProtection(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	root := h.ProfileRoot()
	legacy, err := EnsureProfile(root, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(legacy.StatePath, []byte("legacy-token"), 0600); err != nil {
		t.Fatal(err)
	}
	box, _ := secretbox.New(make([]byte, 32))
	for range 2 {
		if err = h.ConfigureStorage(box); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(legacy.StatePath)
	if !secretbox.IsSealed(string(data)) || strings.Contains(string(data), "legacy-token") {
		t.Fatal("plaintext after upgrade")
	}
	src := Source{Provider: "remote", Endpoint: "wss://a.test"}
	a := ScopedProfile(root, "Alice", "bot", "", src)
	if err := sealFile(box, a.StatePath, a.ID, "token"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []Profile{
		ScopedProfile(root, "alice", "bot", "", src),
		ScopedProfile(root, "Alice", "other", "", src),
		ScopedProfile(root, "Alice", "bot", "other", src),
		ScopedProfile(root, "Alice", "bot", "", Source{Provider: "remote", Endpoint: "wss://b.test"}),
	} {
		var token string
		if a.StatePath == b.StatePath || openFile(box, a.StatePath, b.ID, &token) == nil {
			t.Fatal("profile boundary lost")
		}
	}
	if fi, err := os.Stat(filepath.Clean(a.StatePath)); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("insecure file mode")
	}
	if err := h.Revoke("x", "one", a); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.StatePath); !os.IsNotExist(err) {
		t.Fatal("checkpoint remains")
	}
}

func TestPolicyDeniesRedirectResult(t *testing.T) {
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	h.newEngine = func(string, int, int) (Engine, error) { return newDroppableEngine(), nil }
	ctx := WithPagePolicy(context.Background(), func(raw string) bool { return raw == "https://a.test/" })
	result, err := h.WithAgent(ctx, "key", "chat", "user", "bot", Source{}, Profile{}, func(s *Session) (string, error) {
		return "private page", s.Engine.Navigate(ctx, "https://b.test/")
	})
	if err != ErrOutsidePolicy || result != "" {
		t.Fatal("out-of-policy response exposed")
	}
}
