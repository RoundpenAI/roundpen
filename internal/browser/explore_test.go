package browser

import (
	"context"
	"strings"
	"testing"
)

type readOnlyEngine struct {
	fakeEngine
	hovers int
}

func (e *readOnlyEngine) Hover(context.Context, string) error { e.hovers++; return nil }
func TestExploreIsReadOnly(t *testing.T) {
	e := &readOnlyEngine{}
	rep, err := Explore(t.Context(), e, ExploreOpts{StartURL: "https://example.test/dashboard?token=hidden"})
	if err != nil || rep.Coverage.Pages != 1 || rep.Coverage.InteractiveSeen != 1 || len(e.clicks) > 0 || e.hovers > 0 || strings.Contains(rep.StartURL, "hidden") || strings.Contains(rep.Pages[0].URL, "hidden") {
		t.Fatalf("unexpected exploration %+v %v", rep, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Explore(ctx, e, ExploreOpts{StartURL: "https://other.test/"}); err != context.Canceled || strings.Contains(e.URL(), "other") {
		t.Fatal("navigated after cancellation")
	}
}

func TestValidateStartURL(t *testing.T) {
	if err := ValidateStartURL("http://127.0.0.1:19000/chats"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStartURL("javascript:alert(1)"); err == nil {
		t.Fatal("expected reject")
	}
	if err := ValidateStartURL("/relative"); err == nil {
		t.Fatal("expected reject")
	}
}
