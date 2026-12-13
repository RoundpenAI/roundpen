package storage

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestAccountWorkspaceMigration(t *testing.T) {
	migration, err := os.ReadFile("../../migrations/0014_account_workspaces.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schemaSQL, string(bytes.TrimSpace(migration))) {
		t.Fatal("embedded account workspace migration differs from numbered migration")
	}

	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL to a dedicated test database")
	}
	ctx := t.Context()
	db, err := OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// Temporary tables model an old install without touching any real users.
	exec(`
		CREATE TEMP TABLE users (username text PRIMARY KEY, created_at timestamptz DEFAULT now());
		CREATE TEMP TABLE sandboxes (id text PRIMARY KEY, owner text, workspace_id text,
			created_at timestamptz DEFAULT now(), deleted_at timestamptz);
		INSERT INTO users (username) VALUES ('a.b'), ('a-b'), ('Alice'), ('alice'), ('reused');
		INSERT INTO sandboxes (id,owner,workspace_id,deleted_at) VALUES
			('old', 'a.b','user-a-b', now()), ('live','Alice','user-alice',NULL),
			('orphan', 'gone', 'user-gone', NULL);
		INSERT INTO sandboxes (id,owner,workspace_id,created_at)
		VALUES ('stale','reused','user-reused', now() - interval '1 day');
		SAVEPOINT before_ambiguous;
		INSERT INTO sandboxes (id,owner,workspace_id) VALUES ('shared','a-b','user-a-b');
	`)
	if _, err := tx.ExecContext(ctx, string(migration)); err == nil || !strings.Contains(err.Error(), "multiple owners") {
		t.Fatalf("ambiguous legacy directory should block automatic migration: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT before_ambiguous")
	exec("INSERT INTO sandboxes (id,owner,workspace_id) VALUES ('new','reused','user-reused')")
	if _, err := tx.ExecContext(ctx, string(migration)); err == nil || !strings.Contains(err.Error(), "multiple owners") {
		t.Fatalf("directory shared across account registrations: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT before_ambiguous")
	exec(string(migration))
	workspace := func(login string) string {
		t.Helper()
		var id string
		if err := tx.QueryRowContext(ctx, "SELECT workspace_id FROM users WHERE username=$1", login).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if workspace("a.b") != "user-a-b" || workspace("Alice") != "user-alice" {
		t.Fatal("migration lost a live or soft-deleted workspace binding")
	}
	var retired int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sandboxes WHERE owner LIKE '@retired/%' AND id IN ('orphan', 'stale')").Scan(&retired); err != nil || retired != 2 || workspace("reused") == "user-reused" {
		t.Fatalf("orphan or stale workspace remained discoverable: retired=%d err=%v", retired, err)
	}
	id := workspace("a-b")
	if !strings.HasPrefix(id, "account-") || !strings.HasPrefix(workspace("alice"), "account-") {
		t.Fatal("a different login reused a normalized workspace name")
	}
	exec("DELETE FROM users WHERE username='a.b'; INSERT INTO users (username) VALUES ('a.b')")
	exec(string(migration))
	if workspace("a.b") == "user-a-b" || workspace("a-b") != id {
		t.Fatal("repeated migration rebound a workspace")
	}
}
