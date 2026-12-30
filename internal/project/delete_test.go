package project

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestDeleteProject(t *testing.T) {
	st, as := newTestStores(t)
	ctx := t.Context()
	owner, other := "del-"+uuid.NewString(), "other-"+uuid.NewString()
	insertUser(t, st, owner)
	insertUser(t, st, other)
	sessions := &agentsession.Store{DB: st.DB}
	mux := http.NewServeMux()
	(&Handler{Store: st}).Mount(mux)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	remove := func(user, key string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodDelete, "/v1/projects/"+key, nil)
		if user != "" {
			req = req.WithContext(auth.WithUser(ctx, &storage.User{Username: user}))
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("delete %s returned %d, want %d: %s", key, res.Code, want, res.Body)
		}
	}
	coord, err := as.Create(ctx, owner, assistant.DefaultCoordinatorCreateInput("Demo"))
	check(err)
	p, err := st.Create(ctx, owner, CreateInput{Name: "Demo"}, coord.ID)
	check(err)
	regular, err := as.Create(ctx, owner, assistant.DefaultSystemCreateInput())
	check(err)
	main, err := sessions.Create(ctx, owner, "Main", "sysadmin", "", regular.ID)
	check(err)
	child, err := st.Create(ctx, owner, CreateInput{Name: "Child"}, "")
	check(err)
	check(st.Merge(ctx, owner, child.Key, p.Key))
	sub, err := st.CreateSubscription(ctx, owner, p.ID, SubKindGitHubCI, "org/demo", "")
	check(err)
	remove("", p.Key, 401)
	remove(other, p.ID, 404)
	worker, err := st.CreateWorker(ctx, owner, p.ID, DelegateInput{Title: "Check"}, "")
	check(err)
	remove(owner, p.Key, 409)
	_, err = st.CancelWorker(ctx, worker.ID)
	check(err)
	sid, err := st.RunSession(ctx, owner, p.Key, regular.ID)
	check(err)
	chat, err := sessions.Get(ctx, sid)
	check(err)
	r, err := sessions.BeginRun(ctx, chat, "build", p.RepoPath, "", nil)
	check(err)
	remove(owner, p.Key, 409)
	git := agentsession.GitResult{Base: "head"}
	_, err = sessions.FinishRun(ctx, r.ID, "finished", git, nil)
	check(err)
	remove(owner, p.Key, 204)
	remove(owner, p.ID, 404)
	if _, err = st.GetSubscriptionByKey(ctx, sub.Key); !errors.Is(err, ErrSubNotFound) {
		t.Fatal("subscription not removed", err)
	}
	if _, err = st.GetWorker(ctx, owner, worker.Key); !errors.Is(err, ErrNotFound) {
		t.Fatal("worker not removed", err)
	}
	coord, err = as.Get(ctx, coord.ID)
	check(err)
	if coord.Status != assistant.StatusDisabled {
		t.Fatal("coordinator still active")
	}
	child, err = st.Get(ctx, owner, child.Key)
	check(err)
	if child.ParentKey != "" {
		t.Fatal("child still grouped")
	}
	active, err := sessions.ListByAssistant(ctx, owner, regular.ID, 1)
	check(err)
	if len(active) != 1 || active[0].ID != main.ID {
		t.Fatal("project replaced assistant's primary chat")
	}
	migration, err := os.ReadFile("../../migrations/0047_project_runs.sql")
	check(err)
	_, err = st.DB.ExecContext(ctx, string(migration))
	check(err)
	saved, err := sessions.GetRun(ctx, owner, r.ID)
	check(err)
	if !saved.ProjectDetached || saved.ProjectKey != "" || saved.Repository != p.RepoPath {
		t.Fatalf("unexpected historical run: %+v", saved)
	}
	_, err = st.Create(ctx, owner, CreateInput{Name: "Demo"}, "")
	check(err)
}
