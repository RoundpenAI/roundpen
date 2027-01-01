package browsetask

import (
	"github.com/RoundpenAI/roundpen/internal/browser"
	"strings"
	"testing"
)

func TestPromptAndTitle(t *testing.T) {
	p := PromptFor(KindExplore, "http://127.0.0.1:19000/chats", "try the session ×")
	if !strings.Contains(p, "只读") || !strings.Contains(p, "session ×") {
		t.Fatalf("explore prompt: %s", p)
	}
	v := PromptFor(KindVerify, "http://example.com/", "login form rejects blank password")
	if !strings.Contains(v, "核对") || !strings.Contains(v, "blank password") {
		t.Fatalf("verify prompt: %s", v)
	}
	if TitleFor(KindExplore, "http://127.0.0.1:19000/chats") != "Explore 127.0.0.1:19000" {
		t.Fatalf("title=%q", TitleFor(KindExplore, "http://127.0.0.1:19000/chats"))
	}
	if _, err := NormalizeKind("VERIFY"); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeKind("nope"); err == nil {
		t.Fatal("expected kind error")
	}
}

func TestVerificationNeedsVisibleEvidence(t *testing.T) {
	const target = "https://site.test/receipt"
	r := Report{ExpectedText: "paid"}
	snap := browser.Snapshot{HTTPStatus: 200, URL: target, Title: "paid", Text: "paid"}
	r.Observe(target, snap)
	if r.Matched || r.Note == "" {
		t.Fatal("empty page accepted")
	}
	snap.VisibleText = "order 42 paid"
	r.Observe(target, snap)
	if !r.Matched || r.Note != "" {
		t.Fatal("visible proof missing")
	}
	for _, status := range []int{0, 401, 403, 429, 500} {
		snap.HTTPStatus = status
		r.Observe(target, snap)
		if r.Matched || r.Note == "" {
			t.Fatalf("status %d incorrectly accepted", status)
		}
	}
	snap.HTTPStatus = 200
	snap.URL = "https://site.test/login"
	r.Observe(target, snap)
	if r.Matched {
		t.Fatal("login redirect accepted")
	}
}
