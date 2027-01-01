package project

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestProjectRuns(t *testing.T) {
	st, assistants := newTestStores(t)
	ctx := t.Context()
	owner, other := "proj-"+uuid.NewString(), "other-"+uuid.NewString()
	insertUser(t, st, owner)
	insertUser(t, st, other)
	store := &agentsession.Store{DB: st.DB}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, err := assistants.Create(ctx, owner, assistant.DefaultSystemCreateInput())
	check(err)
	main, err := store.Create(ctx, owner, "primary", "sysadmin", "", a.ID)
	check(err)
	run := func(session *agentsession.Session, path string) *agentsession.Run {
		t.Helper()
		r, err := store.BeginRun(ctx, session, "build", path, "", nil)
		check(err)
		git := agentsession.GitResult{}
		if path != "" {
			git = agentsession.GitResult{Base: "head", Origin: "https://github.com/org/app"}
			check(store.SaveRunGit(ctx, r.ID, git))
		}
		_, err = store.AddRunMessage(ctx, session.ID, r.ID, agentsession.RoleAssistant, "中间done", map[string]any{"type": "assistant", "answerStart": 2})
		check(err)
		_, err = store.FinishRun(ctx, r.ID, "finished", git, nil)
		check(err)
		result, err := store.GetRun(ctx, owner, r.ID)
		check(err)
		return result
	}
	if run(main, "").ProjectKey != "" {
		t.Fatal("standalone Run was grouped")
	}
	first := run(main, "repos/github.com/org/app")
	second := run(main, first.Repository)
	separate := run(main, "other/app")
	if first.ProjectKey == "" || first.ProjectKey != second.ProjectKey || separate.ProjectKey == first.ProjectKey {
		t.Fatal("expected one project per local copy")
	}
	p, err := st.Get(ctx, owner, first.ProjectKey)
	check(err)
	if !p.Automatic || p.RunCount != 2 || p.Name != "app" || p.RepoPath != first.Repository || p.LastRunAt == nil {
		t.Fatal(p)
	}
	// Reopening the project should not invoke the classifier again.
	calls := 0
	h := &Handler{Store: st, Sessions: store, Summarize: func(_ context.Context, _, data string) (string, error) {
		calls++
		if strings.Contains(data, "中间") || strings.Contains(data, separate.Repository) || !strings.Contains(data, "done") {
			t.Fatalf("unexpected model input %s", data)
		}
		return "已完成", nil
	}}
	recap := func(user string, code int) {
		t.Helper()
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, &storage.User{Username: user}), http.MethodPost, "/v1/projects/"+p.Key+"/recap", nil)
		req.SetPathValue("key", p.Key)
		res := httptest.NewRecorder()
		h.recap(res, req)
		if res.Code != code || (code == 200 && !strings.Contains(res.Body.String(), "已完成")) {
			t.Fatalf("unexpected project recap %d %s", res.Code, res.Body)
		}
	}
	recap(other, http.StatusNotFound)
	recap(owner, http.StatusOK)
	recap(owner, http.StatusOK)
	if calls != 1 || !p.Tracked {
		t.Fatal("recap caching or Git state incorrect")
	}
	name, pin := "相册", true
	_, err = st.Update(ctx, owner, p.ID, UpdateInput{Name: &name, Pinned: &pin})
	check(err)
	all, err := st.List(ctx, owner, ListFilter{})
	check(err)
	if len(all) != 2 || all[0].Name != name || !all[0].Pinned {
		t.Fatal(all)
	}
	fresh, err := st.Create(ctx, owner, CreateInput{Name: "New project"}, "")
	check(err)
	recent, err := st.List(ctx, owner, ListFilter{Status: StatusActive, Limit: 2})
	check(err)
	if len(recent) != 2 || recent[0].ID != p.ID || recent[1].ID != fresh.ID {
		t.Fatalf("expected pinned project followed by new project without runs, got %+v", recent)
	}
	if _, err = st.RunSession(ctx, other, p.Key, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	sid, err := st.RunSession(ctx, owner, p.Key, a.ID)
	check(err)
	again, err := st.RunSession(ctx, owner, p.Key, a.ID)
	check(err)
	primary, err := store.ListByAssistant(ctx, owner, a.ID, 1)
	check(err)
	for _, tc := range []struct{ user, session, want string }{
		{owner, sid, p.ID}, {other, sid, ""}, {owner, main.ID, ""},
	} {
		got, err := st.ProjectIDForSession(ctx, tc.user, tc.session)
		check(err)
		if got != tc.want {
			t.Fatalf("issue binding %q, want %q", got, tc.want)
		}
	}
	if sid != again || len(primary) != 1 || primary[0].ID != main.ID {
		t.Fatal("project session leaked into primary")
	}
	sess, err := store.Get(ctx, sid)
	check(err)
	if sess.ProjectID != p.ID {
		t.Fatal(sess)
	}
	if _, err = store.BeginRun(ctx, sess, "oops", separate.Repository, "", nil); err == nil {
		t.Fatal("wrong copy accepted")
	}
	if run(sess, "").ProjectKey != p.Key {
		t.Fatal("project chat lost its binding without Git")
	}
	recap(owner, http.StatusOK)
	if calls != 2 {
		t.Fatal("stale recap after a new Run")
	}
	check(st.Merge(ctx, owner, separate.ProjectKey, p.Key))
	if err = st.Merge(ctx, owner, p.Key, separate.ProjectKey); err == nil {
		t.Fatal("merge cycle allowed")
	}
	if err = st.Merge(ctx, other, separate.ProjectKey, p.Key); err == nil {
		t.Fatal("cross-user merge")
	}
	notes, err := store.SessionProjectNotes(ctx, sid)
	check(err)
	if len(notes) != 2 || notes[0].Result != "done" {
		t.Fatalf("unexpected cross-project context %#v", notes)
	}
	joined := run(main, separate.Repository)
	if joined.ProjectKey != p.Key || joined.Repository != separate.Repository {
		t.Fatal(joined)
	}
	grouped, err := store.ProjectRuns(ctx, owner, "", "", "", p.Key)
	check(err)
	if len(grouped) != 5 {
		t.Fatal(len(grouped))
	}
	if _, err = store.AssignRun(ctx, other, separate.ID, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	detached, err := store.AssignRun(ctx, owner, separate.ID, "")
	check(err)
	if !detached.ProjectDetached || detached.ProjectKey != "" || detached.Repository != separate.Repository {
		t.Fatal(detached)
	}
	check(st.Merge(ctx, owner, separate.ProjectKey, ""))
	// Simulate an unassigned historical Git Run from before the upgrade.
	_, err = st.DB.ExecContext(ctx, `UPDATE agent_runs SET project_id=NULL,repository='legacy/app' WHERE id=$1`, joined.ID)
	check(err)
	migration, err := os.ReadFile("../../migrations/0047_project_runs.sql")
	check(err)
	for range 2 {
		_, err = st.DB.ExecContext(ctx, string(migration))
		check(err)
	}
	historical, err := store.GetRun(ctx, owner, joined.ID)
	check(err)
	if !strings.HasPrefix(historical.ProjectKey, "PRJ-") || historical.ProjectKey == p.Key {
		t.Fatal(historical)
	}
	detached, err = store.GetRun(ctx, owner, separate.ID)
	check(err)
	if detached.ProjectKey != "" {
		t.Fatal("detached Run reappeared after migration")
	}
	linked, err := store.AssignRun(ctx, owner, separate.ID, p.Key)
	check(err)
	if linked.ProjectKey != p.Key || linked.ProjectDetached {
		t.Fatal(linked)
	}
	archived := StatusArchived
	_, err = st.Update(ctx, owner, p.Key, UpdateInput{Status: &archived})
	check(err)
	if run(main, first.Repository).ProjectKey != "" {
		t.Fatal("archived path resurrected")
	}
	if _, err = store.BeginRun(ctx, sess, "archived", "", "", nil); err == nil {
		t.Fatal("archived project accepted work")
	}
}
