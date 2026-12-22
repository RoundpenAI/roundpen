package agentsession

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestRunLifecycle(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL")
	}
	ctx := t.Context()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.MigrateEmbedded(ctx))
	name := "run-" + uuid.NewString()
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO users(username,api_key) VALUES ($1,$1)`, name)
	check(err)
	defer db.SQL.ExecContext(context.Background(), "DELETE FROM users WHERE username=$1", name)
	store := &Store{DB: db.SQL}
	session, err := store.Create(ctx, name, "s", "sysadmin", "", "")
	check(err)
	second, err := store.Create(ctx, name, "s2", "sysadmin", "", "")
	check(err)
	legacy, err := store.AddMessage(ctx, session.ID, RoleUser, "old", nil)
	check(err)
	_, err = store.AddMessage(ctx, session.ID, RoleAssistant, "done", nil)
	check(err)
	check(store.BackfillLegacyRuns(ctx))
	check(store.BackfillLegacyRuns(ctx))
	old, err := store.GetRun(ctx, name, legacy.ID)
	check(err)
	if old.Number != 1 || old.Status != "finished" || old.FinishedAt == nil {
		t.Fatal(old)
	}
	run, err := store.BeginRun(ctx, session, "Fix Bug", "app", "", map[string]string{"type": "user", "display": "/fix bug"})
	check(err)
	if run.Number != 2 || run.Display != "/fix bug" || run.Prompt != "Fix Bug" {
		t.Fatal(run)
	}
	if _, err = store.BeginRun(ctx, second, "concurrent", "", "", nil); !errors.Is(err, ErrRunBusy) {
		t.Fatal(err)
	}
	check(store.Approval(ctx, run.ID, true))
	list, err := store.Runs(ctx, name, "APP", "approval", "")
	check(err)
	if len(list) != 1 || list[0].ID != run.ID {
		t.Fatal(list)
	}
	check(store.Approval(ctx, run.ID, false))
	_, err = store.UpsertRunTool(ctx, session.ID, run.ID, ToolMeta{ToolID: "a", Title: "Bash", Status: "completed", Output: map[string]int{"exitCode": 1}})
	check(err)
	_, err = store.AddRunMessage(ctx, session.ID, run.ID, RoleAssistant, "result", nil)
	check(err)
	status, err := store.FinishRun(ctx, run.ID, "finished", GitResult{Base: "head"}, []byte("patch"))
	check(err)
	if status != "review" {
		t.Fatal(status)
	}
	check(store.SaveCommit(ctx, run.ID, GitResult{Commit: "abc"}))
	if err = store.SaveCommit(ctx, run.ID, GitResult{Commit: "again"}); !errors.Is(err, ErrRunBusy) {
		t.Fatal(err)
	}
	retry, err := store.BeginRun(ctx, session, "Fix Bug", "app", run.ID, nil)
	check(err)
	_, err = store.UpsertRunTool(ctx, session.ID, retry.ID, ToolMeta{ToolID: "a", Title: "Read", Status: "pending"})
	check(err)
	rows, err := store.RunMessages(ctx, run)
	check(err)
	if len(rows) != 3 || rows[0].RunNumber != 2 || rows[0].RunStatus != "review" || rows[1].Content != "Bash" {
		t.Fatal(rows)
	}
	list, err = store.Runs(ctx, name, "/fix", "", retry.ID)
	check(err)
	if len(list) != 1 || list[0].Display != "/fix bug" || list[0].Git.Commit != "abc" || list[0].PatchBytes != 5 || list[0].ReviewReason != "commandFailed" {
		t.Fatal(list)
	}
	if _, err = store.GetRun(ctx, "another", run.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err = store.Patch(ctx, "another", run.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	patch, err := store.Patch(ctx, name, run.ID)
	check(err)
	if string(patch) != "patch" {
		t.Fatal(patch)
	}
	_, err = store.FinishRun(ctx, retry.ID, "interrupted", GitResult{}, nil)
	check(err)
	// Newest window (master ListMessages is oldest-first; ListRecentMessages matches
	// the Runs-era "last N" projection the lifecycle assert needs).
	rows, err = store.ListRecentMessages(ctx, session.ID, 2)
	check(err)
	if len(rows) != 2 || rows[0].RunStatus != "interrupted" || rows[0].RunID != retry.ID {
		t.Fatal(rows)
	}
	// A reply cannot reopen a tracked checkout, a different session or an
	// external executor, even if the client supplies a valid Run ID.
	for _, target := range []struct {
		sess *Session
		id   string
	}{{session, run.ID}, {second, old.ID}} {
		if _, err := store.ContinueRun(ctx, target.sess, target.id, "continue"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("unexpected continuation: %v", err)
		}
	}
	external, err := store.BeginRun(ctx, second, "external", "", "", map[string]string{"executor": "opencode"})
	check(err)
	_, err = store.FinishRun(ctx, external.ID, "finished", GitResult{}, nil)
	check(err)
	if _, err := store.ContinueRun(ctx, second, external.ID, "continue"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("external continuation: %v", err)
	}
	const executor = "model-system/deepseek/ds/deepseek-flash"
	pinned, err := store.BeginRun(ctx, second, "model", "", "", map[string]string{"executor": executor})
	check(err)
	_, err = store.FinishRun(ctx, pinned.ID, "finished", GitResult{}, nil)
	check(err)
	if _, err := store.ContinueRun(ctx, second, pinned.ID, "continue"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("continued with the wrong model", err)
	}
	reply, err := store.ContinueRunWithModel(ctx, second, pinned.ID, "continue", executor)
	check(err)
	if reply.RunID != pinned.ID || !strings.Contains(string(reply.Meta), executor) {
		t.Fatal(reply)
	}
	_, err = store.FinishRun(ctx, pinned.ID, "finished", GitResult{}, nil)
	check(err)
	// Tool identifiers can repeat between turns. A successful follow-up
	// preserves the earlier failure for audit without failing the new turn.
	chat, err := store.BeginRun(ctx, session, "question", "", "", nil)
	check(err)
	_, err = store.UpsertRunTool(ctx, session.ID, chat.ID, ToolMeta{ToolID: "same", Title: "Bash", Status: "failed"})
	check(err)
	_, err = store.FinishRun(ctx, chat.ID, "finished", GitResult{}, nil)
	check(err)
	follow, err := store.ContinueRun(ctx, session, chat.ID, "continue")
	check(err)
	if follow.RunID != chat.ID || follow.RunNumber != chat.Number || follow.ID == chat.ID {
		t.Fatalf("invalid follow-up: %+v", follow)
	}
	check(store.Approval(ctx, chat.ID, true))
	if _, err := store.ContinueRun(ctx, session, chat.ID, "continue"); !errors.Is(err, ErrRunBusy) {
		t.Fatalf("continued through a pending decision: %v", err)
	}
	check(store.Approval(ctx, chat.ID, false))
	_, err = store.UpsertRunTool(ctx, session.ID, chat.ID, ToolMeta{ToolID: "same", Title: "Bash", Status: "completed"})
	check(err)
	status, err = store.FinishRun(ctx, chat.ID, "finished", GitResult{}, nil)
	check(err)
	rows, err = store.RunMessages(ctx, chat)
	check(err)
	if status != "finished" || len(rows) != 4 || rows[1].ID == rows[3].ID {
		t.Fatalf("turn boundaries lost: %s, %d rows", status, len(rows))
	}
	// Each list entry reflects the latest exceptional step, even when a
	// cancellation and an explicit refusal produce identical tool output.
	for _, tc := range []struct{ title, output, outcome, option, reason string }{
		{"Bash", "Permission rejected by user.", "cancelled", "", "approvalCancelled"},
		{"Bash", "Permission rejected by user.", "selected", "reject", "approvalRejected"},
		{"AskUserQuestion", "error: user cancelled the question", "cancelled", "", "questionCancelled"},
		{"Read", "unavailable", "", "", "toolFailed"},
	} {
		_, err = store.ContinueRun(ctx, session, chat.ID, "continue")
		check(err)
		_, err = store.UpsertRunTool(ctx, session.ID, chat.ID, ToolMeta{ToolID: "same", Title: tc.title, Status: "failed", Output: tc.output})
		check(err)
		if tc.outcome != "" {
			_, err = store.AddRunMessage(ctx, session.ID, chat.ID, RolePermission, "", PermissionMeta{ToolID: "same", Outcome: tc.outcome, OptionID: tc.option})
			check(err)
		}
		_, err = store.FinishRun(ctx, chat.ID, "finished", GitResult{}, nil)
		check(err)
		list, err = store.Runs(ctx, name, "question", "review", "")
		check(err)
		if len(list) != 1 || list[0].ReviewReason != tc.reason {
			t.Fatalf("expected %s for %s, got %+v", tc.reason, tc.title, list)
		}
	}
	check(store.Delete(ctx, session.ID))
	if _, err = store.GetRun(ctx, name, retry.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
