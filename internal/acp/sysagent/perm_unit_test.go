package sysagent

import (
	"context"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
)

func newTestAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	a := New(Deps{})
	sid := "s1"
	a.mu.Lock()
	a.sessions[sid] = newSession(sid, "")
	a.mu.Unlock()
	return a, sid
}

func TestApplyToolPerm(t *testing.T) {
	g := &toolGrants{}

	if !g.apply("Bash", "allow") {
		t.Fatal("allow should permit the call")
	}
	if _, cached := g.lookup("Bash", nil); cached {
		t.Fatal("allow must not be cached for the Run")
	}

	if !g.apply("Write", "allow_tool") {
		t.Fatal("allow_tool should permit the call")
	}
	// Run-scoped allow is cached and survives later denies of other tools.
	allowed, cached := g.lookup("Write", nil)
	if !allowed || !cached {
		t.Fatalf("Write should be Run-allowed, got allowed=%v cached=%v", allowed, cached)
	}

	if g.apply("WebFetch", "reject") {
		t.Fatal("reject should deny the call")
	}
	if _, cached = g.lookup("WebFetch", nil); cached {
		t.Fatal("reject-once must not be cached")
	}

	if !g.apply("Edit", "allow_all") {
		t.Fatal("allow_all should permit the call")
	}
	allowed, _ = g.lookup("AnythingElse", nil)
	if !allowed {
		t.Fatal("allow_all should cover every tool")
	}

	if g.apply("Bash", "reject_tool") {
		t.Fatal("reject_tool should deny the call")
	}
	allowed, cached = g.lookup("Bash", nil)
	if allowed || !cached {
		t.Fatal("Bash should be Run-denied")
	}

	// Without a Run, explicit choices still work for this request.
	missing := promptGrants(t.Context())
	if !missing.apply("Bash", "allow_tool") || !missing.apply("Bash", "allow") || missing.apply("Bash", "reject_tool") {
		t.Fatal("unexpected response to an explicit choice")
	}
	if _, cached := missing.lookup("Bash", nil); cached {
		t.Fatal("missing context must not cache decisions")
	}
}

func TestRunGrantIsolation(t *testing.T) {
	for _, option := range []string{"allow_all", "allow_tool", "reject_tool"} {
		t.Run(option, func(t *testing.T) {
			s := newSession("s", "")
			first := s.grantsFor("run-a")
			next := s.grantsFor("run-b")
			first.apply("Bash", option)
			if allowed, cached := s.grantsFor("run-a").lookup("Bash", nil); !cached || allowed != (option != "reject_tool") {
				t.Fatal("follow-up lost its Run grant")
			}
			for _, other := range []*toolGrants{next, s.grantsFor(""), newSession("s", "").grantsFor("run-a")} {
				if _, cached := other.lookup("Bash", nil); cached {
					t.Fatal("grant leaked to a different Run or runtime")
				}
			}
			s.grantsFor("").apply("Write", option)
			if _, cached := s.grantsFor("").lookup("Write", nil); cached {
				t.Fatal("untracked prompts shared a grant")
			}
		})
	}
}

func TestRunGrantCommandScope(t *testing.T) {
	s := newSession("s", "")
	args := []byte(`{"command":"go test ./...","workdir":"/workspace/demo"}`)
	s.grantsFor("first").allowRepeat(args)
	first := s.grantsFor("first")
	if allowed, ok := first.lookup("Bash", args); !ok || !allowed {
		t.Fatal("follow-up lost approval of the same test command")
	}
	for _, other := range []struct {
		g    *toolGrants
		name string
		args []byte
	}{
		{s.grantsFor("second"), "Bash", args},
		{first, "Write", args},
		{first, "Bash", []byte(`{"command":"go test ./...","workdir":"/workspace/other"}`)},
	} {
		if _, ok := other.g.lookup(other.name, other.args); ok {
			t.Fatal("repeat approval exceeded the original Run, tool or arguments")
		}
	}
}

func TestInteractorPlanModeAndAskUserGuard(t *testing.T) {
	a, sid := newTestAgent(t)
	i := a.interactor(sid)

	if i.InPlanMode() {
		t.Fatal("plan mode should start off")
	}
	i.SetPlanMode(true)
	if !i.InPlanMode() {
		t.Fatal("SetPlanMode(true) did not stick")
	}
	// Session isolation: another session is unaffected.
	other := "s2"
	a.mu.Lock()
	a.sessions[other] = newSession(other, "")
	a.mu.Unlock()
	if a.interactor(other).InPlanMode() {
		t.Fatal("plan mode leaked across sessions")
	}
	// setPlanMode on a missing session is a no-op, not a panic.
	a.interactor("missing").SetPlanMode(true)

	// askUser without a connection errors instead of panicking.
	if _, err := i.AskUser(context.Background(), tools.AskQuestion{
		Question: "q?",
		Options:  []tools.AnswerOption{{Label: "A"}, {Label: "B"}},
	}); err == nil {
		t.Fatal("askUser without a connection should fail")
	}
}
