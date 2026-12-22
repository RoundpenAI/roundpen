package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
)

// queueLLM is a minimal OpenAI-compatible stub that answers every request.
func queueLLM(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "ok"},
			}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// queueTestRunner is commandTestRunner plus a live in-process runtime, so the
// queue and steer paths exercise a real manager.Runtime.
func queueTestRunner(t *testing.T, llmURL string) (*runner, *agentsession.Store) {
	t.Helper()
	ctx := context.Background()
	store, db := commandTestStore(t)
	user := fmt.Sprintf("queue-test-%d", time.Now().UnixNano())
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO users (username, api_key, role) VALUES ($1,$1,'user')`, user); err != nil {
		t.Fatal(err)
	}
	sess, err := store.Create(ctx, user, "queue test", "sysadmin", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sys := manager.SysDeps{History: store}
	if llmURL != "" {
		sys.LLM = func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: llmURL + "/llmgw/openai", APIKey: "k", Model: "m"}
		}
	}
	mgr := manager.New(nil, nil, providers.Default(), sys)
	actor := manager.Actor{Username: user, Role: "user", APIKey: "k"}
	rt, err := mgr.Start(ctx, sess.ID, "", "sysadmin", manager.StartOpts{Actor: actor})
	if err != nil {
		t.Fatalf("start runtime: %v", err)
	}
	t.Cleanup(func() { mgr.Stop(sess.ID) })
	r := &runner{
		handler: &Handler{Store: store, ACP: mgr},
		session: sess,
		acp:     mgr,
		rt:      rt,
		actor:   actor,
		ctx:     ctx,
		cancel:  func() {},
		clients: map[*streamClient]struct{}{},
		perms:   map[string]*permWait{},
	}
	return r, store
}

func (r *runner) pendingSnapshot() []pendingItem {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]pendingItem(nil), r.pending...)
}

func setBusy(r *runner, v bool) {
	r.mu.Lock()
	r.busy = v
	r.mu.Unlock()
}

// TestRunnerBusyPromptQueuesAndDrains: prompts sent while busy queue in order
// and run one after another, with the queue shrinking at each hand-off.
// BeginRun (and the user message row) happens on dequeue, not enqueue.
func TestRunnerBusyPromptQueuesAndDrains(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)

	setBusy(r, true)
	r.prompt("first", "c-1", "", "")
	r.prompt("second", "c-2", "", "")

	got := r.pendingSnapshot()
	if len(got) != 2 || got[0].Text != "first" || got[0].ClientMsgID != "c-1" || got[1].Text != "second" {
		t.Fatalf("queue: %+v", got)
	}
	if got[0].ID == "" || got[1].ID == "" || !strings.HasPrefix(got[0].ID, "q-") {
		t.Fatalf("queued items must carry queue handles: %+v", got)
	}
	if rows := r.testRows(t); len(rows) != 0 {
		t.Fatalf("queued prompts must not persist until BeginRun: %+v", rows)
	}

	// The in-flight turn ends: the runner must BeginRun + run the first item,
	// then drain the second.
	r.finishTurn()
	waitFor(t, "queued turns to finish", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !r.busy && len(r.pending) == 0
	})
	rows := r.testRows(t)
	var users int
	for _, m := range rows {
		if m.Role == agentsession.RoleUser {
			users++
		}
	}
	if users < 2 {
		t.Fatalf("expected BeginRun user rows after drain, got %+v", rows)
	}
}

// TestRunnerSteerFallsBackToQueueWhenNoActiveTurn: a steer with a live
// runtime but no running turn queues the message instead of dropping it.
func TestRunnerSteerFallsBackToQueueWhenNoActiveTurn(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)

	setBusy(r, true) // runner believes a turn is up; the ACP side is idle
	r.steer("steered text", "c-steer")

	got := r.pendingSnapshot()
	if len(got) != 1 || got[0].Text != "steered text" || got[0].ClientMsgID != "c-steer" {
		t.Fatalf("steer must queue when no turn is live: %+v", got)
	}
	rows := r.testRows(t)
	if len(rows) != 1 || rows[0].Content != "steered text" {
		t.Fatalf("steered row must be persisted: %+v", rows)
	}
}

// TestRunnerUnqueueRemovesQueuedPrompt: pulling a queued prompt back removes
// it before BeginRun; there is no cancelled message row yet.
func TestRunnerUnqueueRemovesQueuedPrompt(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)

	setBusy(r, true)
	r.prompt("pull me back", "c-x", "", "")
	got := r.pendingSnapshot()
	if len(got) != 1 {
		t.Fatalf("queue: %+v", got)
	}

	dead := newStreamClient(1)
	dead.close()
	r.unqueue(got[0].ID, dead)

	if left := r.pendingSnapshot(); len(left) != 0 {
		t.Fatalf("queue after pull-back: %+v", left)
	}
	if rows := r.testRows(t); len(rows) != 0 {
		t.Fatalf("unqueued prompt must leave no transcript row: %+v", rows)
	}
}

// TestRunnerUnqueueDrainedMessageIsRefused: once a message left the queue the
// pull-back no longer touches it (the client gets an error frame instead).
func TestRunnerUnqueueDrainedMessageIsRefused(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)

	setBusy(r, true)
	r.prompt("already running", "c-run", "", "")
	got := r.pendingSnapshot()

	// Simulate the drain hand-off: take it out of the queue as finishTurn would.
	r.mu.Lock()
	r.pending = nil
	r.mu.Unlock()

	reply := newStreamClient(1)
	r.unqueue(got[0].ID, reply)
	select {
	case v := <-reply.ch:
		out, ok := v.(streamOut)
		if !ok || out.Type != "error" {
			t.Fatalf("expected error frame, got %#v", v)
		}
	case <-time.After(time.Second):
		t.Fatal("expected unqueue error frame")
	}
	reply.close()
}

// TestRunnerClearDropsQueuedPrompts: /clear abandons the queue. Steer rows that
// were already persisted are cancelled; Run prompts queued as q-* simply drop.
func TestRunnerClearDropsQueuedPrompts(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)

	setBusy(r, true)
	r.prompt("doomed one", "c-1", "", "")
	r.prompt("doomed two", "c-2", "", "")
	r.steer("steered doomed", "c-steer")

	r.command("clear", "")

	if left := r.pendingSnapshot(); len(left) != 0 {
		t.Fatalf("clear must empty the queue: %+v", left)
	}
	rows := r.testRows(t)
	if len(rows) != 1 || rows[0].Content != "steered doomed" || !agentsession.IsCancelled(rows[0]) {
		t.Fatalf("only persisted steer row should be cancelled: %+v", rows)
	}
}

func TestOpenCodeRetryKeepsOriginalExecutor(t *testing.T) {
	r, store := queueTestRunner(t, "")
	const executor = "opencode-go/kimi-k3"
	original, err := r.beginTrackedRun(t.Context(), "hello", "", "", map[string]string{"executor": executor})
	if err != nil {
		t.Fatal(err)
	}
	r.cancelTurn()
	if r.openCodeCtx.Err() != context.Canceled {
		t.Fatal("OpenCode context still active")
	}
	r.finishTrackedRun(t.Context(), "cancelled", "cancelled")
	if r.openCodeCtx != nil {
		t.Fatal("context leaked to the next Run")
	}
	prior, err := store.GetRun(t.Context(), r.actor.Username, original.ID)
	if err != nil || prior.Executor != executor {
		t.Fatal("executor not saved", err)
	}
	retry, err := r.beginTrackedRun(t.Context(), "different", "", original.ID, map[string]string{"executor": "opencode"})
	if err != nil || retry.Executor != executor || retry.Prompt != "hello" || r.openCodeCtx == nil {
		t.Fatal("retry was re-routed", err)
	}
	r.finishTrackedRun(t.Context(), "cancelled", "cancelled")
}

func TestOpenCodeHistoryPersistsOnlyOptedInDialogue(t *testing.T) {
	r, store := queueTestRunner(t, "")
	ctx := t.Context()
	meta := map[string]any{"executor": "opencode", "continueChat": true}
	if _, err := r.beginTrackedRun(ctx, "问一", "", "", meta); err != nil {
		t.Fatal(err)
	}
	r.persist(agentsession.RoleTool, "private", nil)
	r.persist(agentsession.RoleAssistant, "答一", nil)
	r.finishTrackedRun(ctx, "finished", "end_turn")
	run, err := r.beginTrackedRun(ctx, "问二", "", "", meta)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListRecentMessages(ctx, r.session.ID, 200)
	if err != nil {
		t.Fatal(err)
	}
	got := agentsession.OpenCodeHistory(rows, run.ID, "opencode", "")
	if !strings.Contains(got, "问一") || !strings.Contains(got, "答一") || strings.Contains(got, "private") || strings.Contains(got, "问二") {
		t.Fatal("unexpected replay", got)
	}
	if ordinary := agentsession.AssistantHistory(rows); len(ordinary) != 0 {
		t.Fatal("OpenCode turns in system assistant history")
	}
	r.finishTrackedRun(ctx, "finished", "end_turn")
}

func TestFollowUpReusesSelectedRun(t *testing.T) {
	llm := queueLLM(t)
	r, store := queueTestRunner(t, llm.URL)
	r.rt.SetEventHandler(r.onEvent)
	ctx := t.Context()
	first, err := r.beginTrackedRun(ctx, "original", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.persist(agentsession.RoleAssistant, "earlier answer", nil)
	r.finishTrackedRun(ctx, "review", "end_turn")
	other, err := r.beginTrackedRun(ctx, "unrelated", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.markRunApproval(true)
	if err := r.followUp(first.ID, "continue"); err == nil || len(r.pendingSnapshot()) != 0 {
		t.Fatal("queued a follow-up during approval")
	}
	r.finishTrackedRun(ctx, "finished", "end_turn")
	if err := r.followUp(first.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "follow-up to finish", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !r.busy
	})
	runs, err := store.Runs(ctx, r.session.UserID, "", "", "")
	if err != nil || len(runs) != 2 || runs[0].ID != other.ID || runs[1].ID != first.ID || runs[1].Status != "finished" {
		t.Fatalf("unexpected runs: %+v, %v", runs, err)
	}
	rows, err := store.RunMessages(ctx, first)
	if err != nil || len(rows) != 4 || rows[0].Content != "original" || rows[1].Content != "earlier answer" ||
		rows[2].RunID != first.ID || rows[2].RunNumber != first.Number || rows[2].Content != "continue" || rows[3].Content != "ok" {
		dump, _ := json.Marshal(rows)
		t.Fatalf("unexpected transcript: %s, %v", dump, err)
	}
	history, err := store.ListModelMessages(ctx, r.session.ID, 20)
	if err != nil || len(history) != 4 || history[0].Content != "original" || history[2].Content != "continue" {
		t.Fatalf("unexpected history: %+v, %v", history, err)
	}
	r.persist(agentsession.RoleEvent, "clear", map[string]string{"type": "clear"})
	if err := r.followUp(first.ID, "continue"); err == nil {
		t.Fatal("reopened a Run across a context reset")
	}
}
