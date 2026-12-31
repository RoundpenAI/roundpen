package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

type stubSlots struct {
	id    string
	user  string
	calls int
	fail  error
}

func (s *stubSlots) EnsureBrowser(_ context.Context, userID string) (*userenv.BrowserTarget, error) {
	s.calls++
	s.user = userID
	if s.fail != nil {
		return nil, s.fail
	}
	return &userenv.BrowserTarget{Key: s.id, Provider: "docker", Managed: true}, nil
}

func (s *stubSlots) BrowserSourceFor(_ string) browser.Source {
	return browser.Source{Provider: "docker"}
}

func TestBrowserBinderUsesSlotSandbox(t *testing.T) {
	hub := browser.NewHub(t.TempDir(), nil)
	// newEngine is unexported; Ensure with Slots still needs a working hub.
	// Use Status after Ensure via a fake by attaching through public API only
	// if Chrome exists — instead check resolveID.
	slots := &stubSlots{id: "sb-browser"}
	b := &BrowserBinder{Hub: hub, Slots: slots, SessionID: "sess-1"}
	id, err := b.resolveID(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if id != "sb-browser" {
		t.Fatalf("hub id=%q", id)
	}
	if slots.user != "alice" || slots.calls != 1 {
		t.Fatalf("slots user=%q calls=%d", slots.user, slots.calls)
	}
	fallback, err := (&BrowserBinder{SessionID: "sess-1"}).resolveID(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if fallback != browser.AgentBrowserID("sess-1") {
		t.Fatalf("fallback=%q", fallback)
	}
}

func TestBrowserDisplayIsRedacted(t *testing.T) {
	for _, name := range []string{"browser_type", "browser_press", "browser_evaluate", "browser_navigate"} {
		safe := BrowserInputForDisplay(name, json.RawMessage(`{"ref":"e1","text":"otp-secret","expression":"secret","url":"https://user:secret@site.test/?code=secret#secret","key":"9"}`))
		if strings.Contains(string(safe), "secret") || strings.Contains(string(safe), "9") {
			t.Errorf("unsafe metadata: %s", safe)
		}
	}
	r := NewRegistry()
	RegisterBrowser(r, &BrowserBinder{})
	for _, name := range []string{"browser_evaluate", "browser_screenshot"} {
		if _, ok := r.Get(name); ok {
			t.Errorf("unrestricted agent tool %s", name)
		}
	}
}
