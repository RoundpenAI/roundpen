package gitcred

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
)

// Use temporary tables on a dedicated connection so no real credentials or
// workspace records are ever read, modified or marked as migrated.
func TestGitCredentialsPostgres(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL to a test database")
	}
	ctx := t.Context()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SQL.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.SQL.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
		CREATE TEMP TABLE users (username TEXT PRIMARY KEY);
		INSERT INTO users VALUES ('alice'), ('bob');
		CREATE TEMP TABLE sandboxes (id TEXT, workspace_id TEXT, deleted_at timestamptz);
		INSERT INTO sandboxes VALUES ('old', 'user-alice', now()), ('new', 'account-bob', NULL)`)
	for _, name := range []string{"0009_user_git_credentials.sql", "0015_legacy_workspace_credentials.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(strings.ReplaceAll(string(sql), "CREATE TABLE IF NOT EXISTS", "CREATE TEMP TABLE"))
	}
	store := &Store{DB: db.SQL}
	c, err := store.Upsert(ctx, "alice", UpsertInput{Host: "github.com", Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upsert(ctx, "alice", UpsertInput{ID: c.ID, Host: "other.test", Token: c.SanitizeForResponse().Token}); err == nil {
		t.Fatal("allowed forwarding existing token to a new host")
	}
	p := NewProxy(store, "https://roundpen.test", "")
	env, _, err := p.ExecEnv(ctx, "bob", false)
	if err != nil || len(env) != 0 {
		t.Fatalf("unexpected grant for bob: %v", err)
	}
	env, revoke, err := p.ExecEnv(ctx, "alice", false)
	if err != nil || revoke == nil {
		t.Fatalf("grant: %v", err)
	}
	defer revoke()
	r := httptest.NewRequest("GET", ProxyPath+c.ID+"/repo/info/refs?service=git-upload-pack", nil)
	for _, v := range env {
		if token, ok := strings.CutPrefix(v, leaseHeader+": "); ok {
			r.Header.Set(leaseHeader, token)
		}
	}
	if err := store.Delete(ctx, "alice", c.ID); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	p.transport = nil // never allow a network call
	p.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("deleted grant: %d", w.Code)
	}

	fs := local.New(t.TempDir())
	path := filepath.Join(fs.Root, "sandboxes/user-alice/workspace/.roundpen/env")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := CleanLegacy(ctx, db.SQL, fs); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); i == 0 && !os.IsNotExist(err) || i == 1 && err != nil {
			t.Fatalf("expected one-time cleanup, pass %d: %v", i, err)
		}
	}
}
