package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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

func TestOpenCodeChatMarkdownGuide(t *testing.T) {
	got := openCodeChatPrompt("previous turn\n", "给我预览")
	if !strings.Contains(got, sysagent.WorkflowGuide) || !strings.Contains(got, sysagent.VerificationGuide) || !strings.Contains(got, sysagent.WebMarkdownGuide) || !strings.HasSuffix(got, "previous turn\nCurrent request:\n给我预览") {
		t.Fatal("missing rendering guidance or changed conversation order")
	}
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

func TestRunControlApprovalScope(t *testing.T) {
	// Each turn requests Bash, then finishes. Exercise the real runner, ACP
	// bridge and permission gate without connecting to a model or a sandbox.
	var samples atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := samples.Add(1)
		if n%2 == 1 {
			cmd := "echo ok"
			if n == 11 {
				// An inert string that matches the mandatory metadata precheck.
				cmd = "echo metadata.google.internal"
			}
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"bash-%d","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"%s\"}"}}]}}]}`, n, cmd)
			return
		}
		if n == 12 {
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), "Blocked by auto mode: Cloud Metadata") {
				t.Error("allow_all bypassed the mandatory precheck")
			}
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	r, store := queueTestRunner(t, srv.URL)
	r.rt.SetEventHandler(r.onEvent)
	r.rt.SetPermissionHandler(r.onPermission)
	client := newStreamClient(128)
	r.subscribe(client)
	defer r.unsubscribe(client)
	var approvals int32
	check := func(turn, want int32) {
		t.Helper()
		waitFor(t, "turn to finish", func() bool {
			s := r.snapshot()
			if s.Perm != nil && s.Perm.Options != nil {
				approvals++
				r.answerPermission(s.Perm.RequestID, "allow_all")
			}
			return !s.Busy
		})
		if samples.Load() != 2*turn || approvals != want {
			t.Fatalf("turn %d: got %d samples and %d approvals, want %d approvals", turn, samples.Load(), approvals, want)
		}
	}
	r.prompt("first", "", "", "")
	check(1, 1)
	runs, err := store.Runs(r.ctx, r.session.UserID, "", "", "")
	if err != nil || len(runs) != 1 {
		t.Fatalf("first Run: %v, %v", runs, err)
	}
	first := runs[0].ID
	if err := r.followUp(first, "continue"); err != nil {
		t.Fatal(err)
	}
	check(2, 1)
	setBusy(r, true)
	r.prompt("queued", "", "", "")
	r.finishTurn()
	check(3, 2)
	if err := r.followUp(first, "back to first"); err != nil {
		t.Fatal(err)
	}
	check(4, 2)
	r.prompt("retry", "", "", first)
	check(5, 3)
	if err := r.followUp(first, "try blocked input"); err != nil {
		t.Fatal(err)
	}
	check(6, 3)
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

func TestCodingRunLifecycle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var input struct {
			Tools    []any
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil || len(input.Tools) != 0 || len(input.Messages) != 2 || input.Messages[0].Role != "system" || !strings.Contains(input.Messages[1].Content, "+saved") {
			t.Errorf("unexpected review input %+v (%v)", input, err)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	r, store := queueTestRunner(t, srv.URL)
	ctx := r.ctx
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := r.session.UserID
	other, err := store.Create(ctx, owner, "other", "sysadmin", "", "")
	check(err)
	repo := "worktrees/rp-" + strings.Repeat("a", 32)
	run, err := store.BeginRun(ctx, r.session, "fix", repo, "", map[string]any{"type": "user", "useRules": true})
	check(err)
	r.setActiveRun(run)
	setBusy(r, true)
	if !run.UseRules || r.direct(streamIn{RunID: "other", Text: "stale", Type: "enqueue"}) || r.direct(streamIn{RunID: "other", Text: "wrong", Type: "steer"}) || !r.direct(streamIn{RunID: run.ID, Text: "next", Type: "enqueue"}) {
		t.Fatal("unexpected routing")
	}
	if p := r.pendingSnapshot(); len(p) != 1 || p[0].Repository != repo || p[0].Meta.(map[string]any)["useRules"] != nil {
		t.Fatalf("bad queue %+v", p)
	}
	for _, candidate := range []string{repo, "", "main", "worktrees/rp-any"} {
		if _, err = store.BeginRun(ctx, other, "same", candidate, "", nil); err != agentsession.ErrRunBusy {
			t.Fatal(candidate, err)
		}
	}
	two, err := store.BeginRun(ctx, other, "other", "worktrees/rp-"+strings.Repeat("b", 32), "", nil)
	check(err)
	for i, code := range []int{1, 0} {
		_, err := store.UpsertRunTool(ctx, r.session.ID, run.ID, agentsession.ToolMeta{ToolID: fmt.Sprint(i), Title: "Bash", Status: "completed", Input: map[string]string{"command": "go test ./...", "workdir": repo}, Output: map[string]int{"exitCode": code}})
		check(err)
	}
	status, err := store.FinishRun(ctx, run.ID, "finished", agentsession.GitResult{Base: "base"}, []byte("+saved"))
	check(err)
	if status != "finished" {
		t.Fatal(status)
	}
	if _, err = r.reviewPrompt(ctx, run.ID, "wrong", "review"); err == nil {
		t.Fatal("cross-checkout review")
	}
	prompt, err := r.reviewPrompt(ctx, run.ID, repo, "review")
	check(err)
	_, err = r.acp.PromptReview(ctx, r.session.ID, prompt, "")
	check(err)
	_, err = store.FinishRun(ctx, two.ID, "finished", agentsession.GitResult{}, nil)
	check(err)
}

func TestDirectedInstructionSurvivesReloadOnce(t *testing.T) {
	testSteerOnce(t, false)
}

func TestRunControlSteerQueuedOnce(t *testing.T) {
	testSteerOnce(t, true)
}

func testSteerOnce(t *testing.T, queued bool) {
	t.Helper()
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch requests.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		case 2:
			seen := 0
			for _, m := range body.Messages {
				if m.Role == "user" && m.Content == "preserve API" {
					seen++
				}
			}
			if seen != 1 {
				t.Errorf("steering delivered %d times", seen)
			}
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	r, _ := queueTestRunner(t, srv.URL)
	r.prompt("implement fix", "", "", "")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no model request")
	}
	id := r.activeRunID()
	action := streamIn{RunID: id, Text: "preserve API", Type: "steer"}
	if queued {
		if !r.direct(streamIn{RunID: id, Text: action.Text, Type: "enqueue"}) {
			t.Fatal("enqueue failed")
		}
		item := r.pendingSnapshot()[0]
		action = streamIn{RunID: id, ID: item.ID, Type: "steer_queued"}
		if r.direct(streamIn{RunID: id, ID: item.ID, Text: "replacement", Type: action.Type}) ||
			r.direct(streamIn{RunID: "stale", ID: item.ID, Type: action.Type}) || len(r.pendingSnapshot()) != 1 {
			t.Fatal("invalid steer mutated queue")
		}
	}
	if !r.direct(action) || len(r.pendingSnapshot()) != 0 || (queued && r.direct(action)) {
		t.Fatal("expected a single active steer")
	}
	unblock()
	waitFor(t, "directed turn", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return !r.busy
	})
	var users, steers int
	for _, m := range r.testRows(t) {
		if m.Role != agentsession.RoleUser {
			continue
		}
		if m.RunID != id {
			t.Fatal("split Run")
		}
		var meta struct{ Type string }
		if err := json.Unmarshal(m.Meta, &meta); err != nil {
			t.Fatal(err)
		}
		if meta.Type == "steer" {
			steers++
		} else {
			users++
		}
	}
	if users != 1 || steers != 1 || requests.Load() != 2 {
		t.Fatalf("user %d steers %d model calls %d", users, steers, requests.Load())
	}
	if r.direct(streamIn{RunID: id, Text: "too late", Type: "steer"}) || len(r.pendingSnapshot()) != 0 {
		t.Fatal("late injection became a new Run")
	}
}

func TestRunControlBadQueueEntryDoesNotBlockLaterWork(t *testing.T) {
	llm := queueLLM(t)
	r, _ := queueTestRunner(t, llm.URL)
	setBusy(r, true)
	r.prompt("restore this draft", "", "../removed", "")
	r.prompt("next", "", "", "")
	client := newStreamClient(32)
	r.subscribe(client)
	defer r.unsubscribe(client)
	r.finishTurn()
	select {
	case frame := <-client.ch:
		out, ok := frame.(streamOut)
		if !ok || out.Type != "queue_failed" || out.Message == "" || out.Event.(pendingItem).Text != "restore this draft" {
			t.Fatalf("missing failed queue entry: %+v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing failed queue entry")
	}
	waitFor(t, "remaining queue to drain", func() bool { return !r.snapshot().Busy })
	rows := r.testRows(t)
	if len(rows) == 0 || rows[0].Content != "next" {
		t.Fatalf("later prompt did not run: %+v", rows)
	}
}

func TestRunControlInterruptAndResumeQueue(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body any
		_ = json.NewDecoder(req.Body).Decode(&body)
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-req.Context().Done():
			}
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	defer close(release)
	r, store := queueTestRunner(t, srv.URL)
	r.rt.SetEventHandler(r.onEvent)
	r.prompt("first", "", "", "")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("missing initial sample")
	}
	id := r.activeRunID()
	if id == "" || r.snapshot().RunID != id || r.direct(streamIn{RunID: "stale", Text: "wrong", Type: "interrupt"}) ||
		!r.direct(streamIn{RunID: id, Text: "later", Type: "enqueue"}) || !r.direct(streamIn{RunID: id, Text: "urgent", Type: "enqueue"}) {
		t.Fatal("unexpected admission")
	}
	action := streamIn{RunID: id, ID: r.pendingSnapshot()[1].ID, Type: "interrupt_queued"}
	if !r.direct(action) || r.direct(action) {
		t.Fatal("expected one priority handoff")
	}
	waitFor(t, "interrupted task to yield to queued work", func() bool { return !r.snapshot().Busy })
	list, err := store.Runs(r.ctx, r.session.UserID, "", "", "")
	if err != nil || len(list) != 3 || list[2].Status != "cancelled" || list[1].Prompt != "urgent" ||
		list[0].Prompt != "later" || list[0].Status != "finished" || list[1].Status != "finished" ||
		requests.Load() != 3 || r.direct(streamIn{RunID: id, Type: "interrupt"}) {
		t.Fatalf("wrong completion order or statuses: %v, calls=%d, %+v", err, requests.Load(), list)
	}
}

func TestRunControlPromoteFullQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &runner{busy: true, runID: "one", runRepo: "checkout", runExecutor: "codex", openCodeCtx: ctx, openCodeCancel: cancel}
	for i := 0; i < 8; i++ {
		if !r.direct(streamIn{RunID: "one", Text: fmt.Sprint(i), Type: "enqueue"}) {
			t.Fatal("failed to enqueue")
		}
	}
	before := r.pendingSnapshot()
	for _, action := range []streamIn{
		{Type: "enqueue", RunID: "one", Text: "overflow"},
		{Type: "steer_queued", RunID: "one", ID: before[3].ID},
		{Type: "interrupt_queued", RunID: "one", ID: "q-removed"},
		{Type: "interrupt_queued", RunID: "stale", ID: before[3].ID},
		{Type: "interrupt_queued", RunID: "one", ID: before[3].ID, Text: "replacement"},
	} {
		if r.direct(action) || ctx.Err() != nil || len(r.pending) != 8 {
			t.Fatal("invalid action changed the queue or interrupted", action)
		}
	}
	if !r.direct(streamIn{Type: "interrupt_queued", RunID: "one", ID: before[3].ID}) || ctx.Err() == nil || len(r.pending) != 8 {
		t.Fatal("full queue cannot promote a pending message")
	}
	for index, old := range []int{3, 0, 1, 2, 4, 5, 6, 7} {
		item := r.pending[index]
		if item.ID != before[old].ID || item.Text != fmt.Sprint(old) || item.Repository != "checkout" || item.Meta.(map[string]any)["executor"] != "codex" {
			t.Fatalf("unexpected pending item %#v", item)
		}
	}
}

func TestRunControlExternalApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pw := &permWait{cancel: make(chan struct{})}
	r := &runner{busy: true, runID: "one", runRepo: "checkout", runExecutor: "codex", openCodeCtx: ctx, openCodeCancel: cancel, perms: map[string]*permWait{"p": pw}}
	if r.direct(streamIn{RunID: "one", Text: "wrong", Type: "steer"}) || !r.direct(streamIn{RunID: "one", Text: "later", Type: "enqueue"}) || ctx.Err() != nil {
		t.Fatal("queue must work without steering or approving a tool")
	}
	if !r.direct(streamIn{RunID: "one", Type: "interrupt"}) || ctx.Err() == nil || len(r.pending) != 1 || r.pending[0].Repository != "checkout" || r.pending[0].Meta.(map[string]any)["executor"] != "codex" {
		t.Fatal("interrupt must keep queued work and the selected executor")
	}
	select {
	case <-pw.cancel:
	default:
		t.Fatal("approval still waiting")
	}
}
