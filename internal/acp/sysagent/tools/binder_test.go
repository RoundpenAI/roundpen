package tools

import (
	"testing"

	"github.com/RoundpenAI/roundpen/internal/browser"
)

func TestBrowserBinderUsesChatSession(t *testing.T) {
	hub := browser.NewHub(t.TempDir(), nil)
	defer hub.Close()
	b := &BrowserBinder{Hub: hub}
	if _, err := b.resolveID(); err == nil {
		t.Fatal("a missing session must not resolve to a shared browser")
	}
	for _, id := range []string{"one", "two"} {
		b.SessionID = id
		key, err := b.resolveID()
		if err != nil || key != browser.AgentBrowserID(id) {
			t.Fatalf("id=%s, key=%s, err=%v", id, key, err)
		}
		if hub.StatusEx(key).Attached {
			t.Fatal("resolving the key launched a browser")
		}
	}
}
