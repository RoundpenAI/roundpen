package sandbox_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
)

type clearFailure struct{ *memStore }

func (clearFailure) ClearDefaultInCategory(context.Context, string, string, string) error {
	return errors.New("default update failed")
}

func TestPersistentWorkspaceSurvivesCreateRollback(t *testing.T) {
	ctx := userCtx("alice")
	svc, store, root := newTestService(t, newStubBackend("stub"))
	req := sandbox.CreateRequest{Name: "agent-alice", Category: "Agent", IsDefault: true, AccountWorkspace: true}
	first, err := svc.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(first.WorkspacePath, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	assertPreserved := func() {
		t.Helper()
		if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
			t.Fatalf("lost persistent data: %s, err=%v", data, err)
		}
	}
	if _, err := svc.Create(ctx, req); !errors.Is(err, sandbox.ErrConflict) {
		t.Fatalf("duplicate create: %v", err)
	}
	assertPreserved()
	failing := sandbox.NewService(clearFailure{store}, newStubBackend("stub"), local.New(root), "host", time.Minute, nil)
	if _, err := failing.Create(ctx, req); err == nil {
		t.Fatal("expected failed default update")
	}
	assertPreserved()
	if err := svc.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := svc.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || second.WorkspacePath != first.WorkspacePath {
		t.Fatalf("replacement instance: %+v, previous: %+v", second, first)
	}
	assertPreserved()
}

// Exercise the actual primary key, owner/name and slot constraints. No Docker
// engine is needed. The test uses only a randomly named account in a test DB.
func TestAccountWorkspaceSlotPostgres(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL to a dedicated test database")
	}
	name := "reuse-" + uuid.NewString()
	ctx := userCtx(name)
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	users := storage.NewUserStore(db)
	account := storage.User{Username: name, APIKey: "rp-" + uuid.NewString()}
	if err := users.Upsert(ctx, account); err != nil {
		t.Fatal(err)
	}
	defer users.Delete(ctx, name)
	store := storage.NewSandboxStore(db)
	workspaceID, err := store.AccountWorkspaceID(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.SQL.ExecContext(ctx, "DELETE FROM sandboxes WHERE workspace_id=$1", workspaceID)
	be := newStubBackend("stub")
	svc := sandbox.NewService(store, be, local.New(t.TempDir()), "test", time.Minute, nil)
	slots := &userenv.Service{Store: &userenv.Store{DB: db.SQL}, Sandboxes: svc}
	first, err := slots.EnsureAgent(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(first.WorkspacePath, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	be.startErr = errors.New("start failed")
	if _, err := slots.EnsureAgent(ctx, name); !errors.Is(err, be.startErr) {
		t.Fatalf("expected start failure, got %v", err)
	}
	be.startErr = nil
	replacement, err := slots.EnsureAgent(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == replacement.ID || replacement.WorkspaceID != workspaceID || replacement.WorkspacePath != first.WorkspacePath {
		t.Fatalf("incorrect replacement %+v", replacement)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatalf("lost data after retry: %s, err=%v", data, err)
	}
	if err := users.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, replacement); !errors.Is(err, sandbox.ErrNotFound) {
		t.Fatalf("a late instance update restored retired ownership: %v", err)
	}
	if err := users.Upsert(ctx, account); err != nil {
		t.Fatal(err)
	}
	newWorkspaceID, err := store.AccountWorkspaceID(ctx, name)
	if err != nil || newWorkspaceID == workspaceID {
		t.Fatalf("re-registered account reused prior workspace: %q, err=%v", newWorkspaceID, err)
	}
	defer db.SQL.ExecContext(ctx, "DELETE FROM sandboxes WHERE workspace_id=$1", newWorkspaceID)
	fresh, err := slots.EnsureAgent(ctx, name)
	if err != nil || fresh.WorkspaceID != newWorkspaceID {
		t.Fatalf("re-registered account adopted old instance: %+v, err=%v", fresh, err)
	}
}
