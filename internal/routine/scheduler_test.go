package routine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

type ownerEnv struct {
	readyEnv
	job, browser int
	fail         bool
}

func (e *ownerEnv) EnsureAgentJob(ctx context.Context, id string) (*sandbox.Sandbox, error) {
	a, ok := authz.From(ctx)
	if !ok || a.Username != id || a.Admin {
		return nil, sandbox.ErrUnauthorized
	}
	e.job++
	if e.fail {
		return nil, fmt.Errorf("job: %w", sandbox.ErrUnauthorized)
	}
	return &sandbox.Sandbox{Owner: id}, nil
}

func (e *ownerEnv) EnsureBrowser(ctx context.Context, id string) (*userenv.BrowserTarget, error) {
	a, ok := authz.From(ctx)
	if !ok || a.Username != id || a.Admin {
		return nil, sandbox.ErrUnauthorized
	}
	e.browser++
	return &userenv.BrowserTarget{}, nil
}

func TestSchedulerOwnerAndFailureStreak(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()
	const owner = "scheduled-owner"
	insertUser(t, st, owner)
	insertAssistant(t, st, "asst-schedule", owner)
	rt, err := st.Create(ctx, owner, CreateInput{
		AssigneeAssistantID: "asst-schedule", Title: "check", Autonomy: AutonomyBrowse,
		Hosts: []string{"example.com"}, Cron: "*/20 * * * *", Timezone: "UTC",
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &ownerEnv{}
	exec := &fakeExec{store: st, user: owner}
	r := &Runner{Store: st, Users: oneUser{u: &storage.User{Username: owner}},
		Assistants: &assistant.Store{DB: st.DB}, Envs: env, Starter: exec, ACP: exec}
	fire := func(fail bool, want int) *Run {
		t.Helper()
		if _, err := st.DB.ExecContext(ctx, "UPDATE routines SET next_run_at=$2 WHERE id=$1", rt.ID, time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		claims, err := st.ClaimDue(ctx, 1)
		if err != nil || len(claims) != 1 {
			t.Fatalf("claims=%v err=%v", len(claims), err)
		}
		env.fail = fail
		incoming := ctx
		if fail {
			incoming = authz.WithActor(ctx, authz.Actor{Username: "other", Admin: true})
		}
		r.execute(incoming, claims[0])
		run, err := st.GetRunByID(ctx, claims[0].Run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if fail {
			if run.Status != RunFailed || !strings.Contains(run.Summary, "鉴权失败") || !strings.Contains(run.Error, "unauthorized") {
				t.Fatalf("failure: %+v", run)
			}
			// A late second result must not count as another failure.
			if line, err := st.failRun(ctx, run.ID, "duplicate", "", false); err != nil || line != "" {
				t.Fatalf("duplicate %q %v", line, err)
			}
		} else if run.Status != RunSucceeded {
			t.Fatalf("success: %+v", run)
		}
		var got int
		if err := st.DB.QueryRowContext(ctx, "SELECT consecutive_failures FROM routines WHERE id=$1", rt.ID).Scan(&got); err != nil || got != want {
			t.Fatalf("streak=%d want=%d err=%v", got, want, err)
		}
		return run
	}
	fire(true, 1)
	fire(true, 2)
	fire(false, 0)
	fire(true, 1)
	fire(true, 2)
	last := fire(true, 3)
	paused, _, err := st.Get(ctx, owner, rt.ID)
	if err != nil || paused.Status != StatusPaused || paused.NextRunAt != nil || !strings.Contains(last.Summary, "自动暂停") {
		t.Fatalf("pause: %+v %+v %v", paused, last, err)
	}
	status := StatusActive
	if _, err := st.Update(ctx, owner, rt.ID, UpdateInput{Status: &status}); err != nil {
		t.Fatal(err)
	}
	fire(true, 1)
	if env.job != 7 || env.browser != 1 || exec.starts != 1 {
		t.Fatalf("env=%+v starts=%d", env, exec.starts)
	}
}

func TestSchedulerDeliversOnlyToSourceChat(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()
	const owner = "scheduled-chat"
	insertUser(t, st, owner)
	insertUser(t, st, "another-owner")
	insertAssistant(t, st, "source-assistant", owner)
	sessions := &agentsession.Store{DB: st.DB}
	create := func(user, assistantID string) string {
		id, err := sessions.Create(ctx, user, "chat", "sysadmin", "", assistantID)
		if err != nil {
			t.Fatal(err)
		}
		return id.ID
	}
	source := create(owner, "source-assistant")
	latest := create(owner, "source-assistant")
	other := create("another-owner", "")
	r := &Runner{Sessions: sessions}
	c := Claim{Routine: Routine{UserID: owner, Key: "RTN-1", CreatedByAssistantID: "source-assistant", AssigneeAssistantID: "source-assistant"}, Run: Run{Key: "RUN-1"}}
	for _, id := range []string{"", "missing", other, source} {
		c.Routine.CreatedBySessionID = id
		r.deliver(ctx, c, RunSucceeded, "done")
	}
	c.Run.Key = "RUN-2"
	r.deliver(ctx, c, RunSucceeded, "new result")
	stored, err := sessions.ListModelMessages(ctx, source, 10)
	if err != nil || len(stored) > 0 {
		t.Fatalf("routine entered model context: %+v, %v", stored, err)
	}
	recent, err := sessions.ListByAssistant(ctx, owner, "source-assistant", 1)
	if err != nil || len(recent) != 1 || recent[0].ID != latest {
		t.Fatal("notification moved the original chat to the front")
	}
	for id, want := range map[string]int{latest: 0, other: 0, source: 1} {
		msgs, err := sessions.ListMessages(ctx, id, 10)
		if err != nil || len(msgs) != want || (want == 1 && !strings.Contains(msgs[0].Content, "new result")) {
			t.Fatalf("messages=%d want=%d err=%v", len(msgs), want, err)
		}
	}
}
