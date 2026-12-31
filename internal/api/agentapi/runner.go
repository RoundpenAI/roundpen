package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	"github.com/RoundpenAI/roundpen/internal/automode"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/webpush"
)

// turnTimeout caps one prompt turn (thinking + tools + replies + permission
// waits). Multi-step coding work routinely exceeds 10 minutes; keep a safety
// bound so a hung LLM stream cannot occupy the concurrency gate forever.
const turnTimeout = 2 * time.Hour

func isDeadlineExceeded(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// ACP wraps the deadline as JSON-RPC -32603 Internal error.
	return strings.Contains(err.Error(), "context deadline exceeded")
}

func turnErrorMessage(err error) string {
	if isDeadlineExceeded(err) {
		return fmt.Sprintf("本轮工作超时（超过 %s），已停止。可拆成更小的任务再试。", formatTurnTimeout(turnTimeout))
	}
	return unwrapPromptErr(err)
}

func formatTurnTimeout(d time.Duration) string {
	if d%(time.Hour) == 0 && d >= time.Hour {
		h := int(d / time.Hour)
		if h == 1 {
			return "1 小时"
		}
		return fmt.Sprintf("%d 小时", h)
	}
	if d%(time.Minute) == 0 && d >= time.Minute {
		m := int(d / time.Minute)
		return fmt.Sprintf("%d 分钟", m)
	}
	return d.String()
}

// permWait tracks an outstanding interactive permission request that may outlive
// any single stream attachment.
type permWait struct {
	input       any
	ch          chan string
	title       string
	options     any
	ticketID    string
	multiSelect bool

	// cancel is closed by /clear to abandon the dialog (the turn it belongs to
	// is being cancelled anyway); cancelOnce keeps the close idempotent.
	cancel     chan struct{}
	cancelOnce sync.Once
}

// pendingItem is a user prompt queued while a turn is in flight. ID is a
// queue-handle (and becomes the Run / user-message id once BeginRun runs on
// dequeue). ClientMsgID echoes the sender's optimistic row. Meta is applied to
// the BeginRun user message (slash-command display fields); it is not sent on
// the queue SSE frame.
type pendingItem struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	ClientMsgID string `json:"clientMsgId,omitempty"`
	Repository  string `json:"repository,omitempty"`
	RetryOf     string `json:"retryOf,omitempty"`
	RunID       string `json:"runId,omitempty"`
	Meta        any    `json:"-"`
}

// runner owns the ACP turn lifecycle for one agent session: prompt execution,
// reply/thought buffering, permission handling, message persistence, and event
// fan-out to all connected stream clients (SSE). Closing a tab or switching
// tabs no longer interrupts generation; connections simply attach/detach.
type runner struct {
	handler *Handler
	session *agentsession.Session
	acp     *manager.Manager
	rt      *manager.Runtime
	// actor is the identity the runtime was started with; /clear reuses it to
	// restart the runtime.
	actor manager.Actor
	// profile is the ACP persona (coordinator / worker role / ""); kept so
	// /clear and reconnects restore the same tool surface.
	profile string

	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	clients      map[*streamClient]struct{}
	busy         bool
	mode         string
	clearPending bool          // /clear arrived mid-turn; reset once the turn ends
	pending      []pendingItem // queued prompts while a turn is in progress
	queueVer     uint64        // monotonic queue-snapshot version (frame ordering)

	reply       strings.Builder
	answerStart int // byte offset after the last tool boundary in reply
	thought     strings.Builder
	thinkAt     time.Time

	perms map[string]*permWait

	// Active Run for the in-flight turn (empty when none / steer-only).
	interrupting   bool
	runID          string
	reviewOf       string
	useRules       bool
	runRepo        string
	runExecutor    string
	openCodeCtx    context.Context
	openCodeCancel context.CancelFunc
	inspectCancel  context.CancelFunc
}

// subscribe attaches a stream client to the runner's broadcast.
func (r *runner) subscribe(c *streamClient) {
	r.mu.Lock()
	r.clients[c] = struct{}{}
	r.mu.Unlock()
}

// unsubscribe removes a stream client from the session and closes its sink.
func (r *runner) unsubscribe(c *streamClient) {
	r.mu.Lock()
	delete(r.clients, c)
	r.mu.Unlock()
	c.close()
}

func (r *runner) broadcast(v any) {
	r.mu.Lock()
	clients := make([]*streamClient, 0, len(r.clients))
	for c := range r.clients {
		clients = append(clients, c)
	}
	runID := r.runID
	r.mu.Unlock()
	if out, ok := v.(streamOut); ok && out.RunID == "" && runID != "" {
		out.RunID = runID
		v = out
	}
	for _, c := range clients {
		c.write(v)
	}
}

func (r *runner) canSteerLocked() bool {
	return r.rt.SteerCapable() && r.openCodeCtx == nil && r.reviewOf == "" && !r.interrupting
}

// snapshot returns the current runner state so a freshly-connected client can
// rebuild its UI without losing the in-progress turn.
type statusSnapshot struct {
	RunID   string        `json:"runId,omitempty"`
	Type    string        `json:"type"` // "status"
	Busy    bool          `json:"busy"`
	Reply   string        `json:"reply,omitempty"`
	Thought string        `json:"thought,omitempty"`
	Perm    *permSnapshot `json:"perm,omitempty"`
	Pending []pendingItem `json:"pending,omitempty"`
	// Steer controls whether queued messages can be sent to the active Run.
	Steer    bool   `json:"steer"`
	QueueVer uint64 `json:"queueVersion"`
}

// queueSnapshot is the full queue state broadcast on every change. Clients
// keep the highest version so frames that arrive out of order are dropped.
type queueSnapshot struct {
	Type    string        `json:"type"` // "queue"
	Steer   bool          `json:"steer"`
	Version uint64        `json:"version"`
	Items   []pendingItem `json:"items"`
}

type permSnapshot struct {
	RunID       string `json:"runId,omitempty"`
	Input       any    `json:"input,omitempty"`
	RequestID   string `json:"requestId"`
	Title       string `json:"title"`
	Options     any    `json:"options"`
	TicketID    string `json:"ticketId,omitempty"`
	MultiSelect bool   `json:"multiSelect,omitempty"`
}

func (r *runner) snapshot() statusSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := make([]pendingItem, len(r.pending))
	copy(items, r.pending)
	s := statusSnapshot{
		Type:     "status",
		RunID:    r.runID,
		Busy:     r.busy,
		Reply:    r.reply.String(),
		Thought:  r.thought.String(),
		Pending:  items,
		Steer:    r.canSteerLocked(),
		QueueVer: r.queueVer,
	}
	for reqID, pw := range r.perms {
		s.Perm = &permSnapshot{
			RunID:       r.runID,
			RequestID:   reqID,
			Title:       pw.title,
			Input:       pw.input,
			Options:     pw.options,
			TicketID:    pw.ticketID,
			MultiSelect: pw.multiSelect,
		}
		break
	}
	return s
}

// queueFrame builds a fresh queue snapshot; safe to call without the lock.
func (r *runner) queueFrame() queueSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queueFrameLocked()
}

// queueFrameLocked bumps the snapshot version and copies the queue.
// Caller must hold r.mu.
func (r *runner) queueFrameLocked() queueSnapshot {
	r.queueVer++
	items := make([]pendingItem, len(r.pending))
	copy(items, r.pending)
	return queueSnapshot{
		Type:    "queue",
		Steer:   r.canSteerLocked(),
		Version: r.queueVer,
		Items:   items,
	}
}

// persist saves a row in the session transcript (linked to the active Run).
func (r *runner) persist(role, content string, meta any) {
	_, _ = r.handler.Store.AddRunMessage(r.ctx, r.session.ID, r.activeRunID(), role, content, meta)
}

// persistUser writes a user row and returns its id ("" when unpersisted).
func (r *runner) persistUser(text string, meta any) string {
	msg, err := r.handler.Store.AddRunMessage(r.ctx, r.session.ID, r.activeRunID(), agentsession.RoleUser, text, meta)
	if err != nil || msg == nil {
		return ""
	}
	return msg.ID
}

// flushThought persists any buffered reasoning text as a thought row and resets
// the buffer.  This is called at transitions (message / tool / plan / permission
// boundaries) so that the client sees each discrete thought block.
func (r *runner) flushThought() {
	r.mu.Lock()
	text := strings.TrimSpace(r.thought.String())
	r.thought.Reset()
	var dur int64
	if !r.thinkAt.IsZero() {
		dur = time.Since(r.thinkAt).Milliseconds()
		r.thinkAt = time.Time{}
	}
	r.mu.Unlock()
	if text == "" {
		return
	}
	r.persist(agentsession.RoleThought, text, map[string]any{
		"type":       "thought",
		"durationMs": dur,
	})
}

// flushBefore resets the thought buffer for the given event type.
func (r *runner) flushBefore(typ string) {
	switch typ {
	case "agent_message", "tool_call", "tool_call_update", "plan", "permission":
		r.flushThought()
	}
}

// Attach only public assistant text to the next action. The complete reply
// stays intact for history replay. Call with r.mu held.
func (r *runner) takeProgressLocked() string {
	text := strings.TrimSpace(r.reply.String()[r.answerStart:])
	r.answerStart = r.reply.Len()
	return text
}

// onEvent is wired to the ACP bridge exactly once per runtime.
func (r *runner) onEvent(ev acpclient.Event) {
	r.broadcast(streamOut{Type: "event", Event: ev})
	r.flushBefore(ev.Type)
	switch ev.Type {
	case "agent_message":
		if ev.Text == "" {
			return
		}
		r.mu.Lock()
		r.reply.WriteString(ev.Text)
		r.mu.Unlock()
	case "agent_thought":
		if ev.Text == "" {
			return
		}
		r.mu.Lock()
		if r.thought.Len() == 0 {
			r.thinkAt = time.Now()
		}
		r.thought.WriteString(ev.Text)
		r.mu.Unlock()
	case "tool_call", "tool_call_update":
		// Late updates to a running tool must not split an answer in progress.
		var progress string
		if ev.Type == "tool_call" {
			r.mu.Lock()
			progress = r.takeProgressLocked()
			r.mu.Unlock()
		}
		var changes any
		if ev.Changes != nil {
			changes = ev.Changes
		}
		_, _ = r.handler.Store.UpsertRunTool(r.ctx, r.session.ID, r.activeRunID(), agentsession.ToolMeta{
			Progress: progress,
			Changes:  changes,
			Type:     "tool_call",
			ToolID:   ev.ToolID,
			Title:    ev.Title,
			Status:   ev.Status,
			Kind:     ev.Kind,
			Input:    ev.Input,
			Output:   ev.Output,
		})
	case "repo_rules", "executor_model":
		r.persist(agentsession.RoleEvent, ev.Text, map[string]string{"type": ev.Type})
	case "plan":
		text := strings.TrimSpace(ev.Text)
		if text == "" {
			text = "plan"
		}
		r.persist(agentsession.RoleEvent, text, map[string]any{"type": "plan", "steps": ev.Steps})
	case "permission":
		title := strings.TrimSpace(ev.Title)
		if title == "" {
			title = "tool"
		}
		outcome := ev.Status
		if outcome == "" {
			outcome = "auto"
		}
		r.persist(agentsession.RolePermission, title+" · "+ev.Text, agentsession.PermissionMeta{
			Type:     "permission",
			Title:    title,
			OptionID: ev.Text,
			Outcome:  outcome,
			ToolID:   ev.ToolID,
		})
	}
}

func mergeClientMsgID(meta any, clientMsgID string) any {
	if clientMsgID == "" {
		return meta
	}
	switch m := meta.(type) {
	case map[string]string:
		out := make(map[string]string, len(m)+1)
		for k, v := range m {
			out[k] = v
		}
		out["clientMsgId"] = clientMsgID
		return out
	case map[string]any:
		out := make(map[string]any, len(m)+1)
		for k, v := range m {
			out[k] = v
		}
		out["clientMsgId"] = clientMsgID
		return out
	default:
		return map[string]string{"type": "user", "clientMsgId": clientMsgID}
	}
}

// prompt queues a new user message and starts a turn if the runner is idle.
func (r *runner) prompt(text, clientMsgID, repository, retryOf string) {
	r.startUserTurn(text, map[string]string{"type": "user"}, clientMsgID, repository, retryOf)
}

// startUserTurn creates a tracked Run (and user turn) and runs it, or queues
// the prompt while busy (BeginRun happens on dequeue). meta carries the row's
// display information: plain prompts use {"type":"user"}, slash commands add
// the command name and the text the user typed (persisted content is the
// expanded instruction text).
func (r *runner) startUserTurn(text string, meta any, clientMsgID, repository, retryOf string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	meta = mergeClientMsgID(meta, clientMsgID)
	r.mu.Lock()
	if r.busy {
		r.pending = append(r.pending, pendingItem{
			ID:          fmt.Sprintf("q-%d", r.queueVer+1+uint64(len(r.pending))),
			Text:        text,
			ClientMsgID: clientMsgID,
			Repository:  repository,
			RetryOf:     retryOf,
			Meta:        meta,
		})
		r.mu.Unlock()
		r.broadcast(r.queueFrame())
		return
	}
	r.mu.Unlock()

	run, err := r.beginTrackedRun(r.ctx, text, repository, retryOf, meta)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, agentsession.ErrRunBusy) {
			msg = "a Run is already using this workspace"
		}
		r.broadcast(streamOut{Type: "error", Message: msg})
		return
	}
	r.mu.Lock()
	r.beginTurnLocked(run.Prompt)
	r.mu.Unlock()
}

// steer injects a user message into the running turn, falling back to the
// queue when the provider cannot steer or the turn ended under us. The row is
// persisted first, so neither path can lose it.
func (r *runner) steer(text, clientMsgID string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	id := r.persistUser(text, mergeClientMsgID(map[string]string{"type": "user"}, clientMsgID))
	r.mu.Lock()
	if !r.busy {
		// Nothing in flight to steer into: run it as a normal turn.
		r.beginTurnLocked(text)
		r.mu.Unlock()
		return
	}
	if err := r.rt.Steer(text); err == nil {
		r.mu.Unlock()
		return
	}
	// Unsupported provider, no active turn, or a full inbox: queue instead.
	r.pending = append(r.pending, pendingItem{ID: id, Text: text, ClientMsgID: clientMsgID})
	r.mu.Unlock()
	r.broadcast(r.queueFrame())
}

func (r *runner) pendingIndexLocked(id string) int {
	for i, item := range r.pending {
		if item.ID == id {
			return i
		}
	}
	return -1
}

// unqueue pulls a queued message back before it runs. The store call runs
// under the lock so a message can never be drained into a turn between the
// queue removal and the cancelled marker.
func (r *runner) unqueue(messageID string, c *streamClient) {
	r.mu.Lock()
	idx := r.pendingIndexLocked(messageID)
	if idx < 0 {
		r.mu.Unlock()
		c.write(streamOut{Type: "error", Message: "消息已开始执行，无法撤回"})
		return
	}
	// Queued Runs are not persisted until dequeue; only cancel a real message row.
	if !strings.HasPrefix(messageID, "q-") {
		if err := r.handler.Store.CancelMessage(r.ctx, r.session.ID, messageID); err != nil {
			r.mu.Unlock()
			c.write(streamOut{Type: "error", Message: "撤回失败，请重试"})
			return
		}
	}
	r.pending = append(r.pending[:idx], r.pending[idx+1:]...)
	r.mu.Unlock()
	r.broadcast(r.queueFrame())
}

func (r *runner) beginTurnLocked(text string) {
	r.busy = true
	r.reply.Reset()
	r.answerStart = 0
	r.thought.Reset()
	r.thinkAt = time.Time{}
	go r.runTurn(text)
}

func (r *runner) runTurn(text string) {
	ctx, cancel := context.WithTimeout(r.ctx, turnTimeout)
	defer cancel()
	_ = r.executeTurn(ctx, text, nil)
	r.finishTurn()
}

// promptAndWait persists a user turn and runs it synchronously so callers
// (project workers) can wait for completion while SSE clients see the same
// stream as an interactive chat.
func (r *runner) promptAndWait(ctx context.Context, text, executor string, job *manager.OpenCodeJob) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	r.mu.Lock()
	if r.busy {
		r.mu.Unlock()
		return fmt.Errorf("session busy")
	}
	r.mu.Unlock()
	var meta any
	if executor != "" {
		meta = map[string]string{"type": "user", "executor": executor}
	}
	run, err := r.beginTrackedRun(ctx, text, "", "", meta)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.busy = true
	r.reply.Reset()
	r.answerStart = 0
	r.thought.Reset()
	r.thinkAt = time.Time{}
	r.mu.Unlock()

	runCtx, cancel := context.WithTimeout(ctx, turnTimeout)
	defer cancel()
	err = r.executeTurn(runCtx, run.Prompt, job)
	r.finishTurn()
	return err
}

func (r *runner) executeTurn(ctx context.Context, text string, job *manager.OpenCodeJob) error {
	// Tell connected clients a turn started (queued turn, other tabs) so the
	// composer locks immediately, not on the first streamed event.
	r.broadcast(r.snapshot())

	promptText := text
	r.mu.Lock()
	runID := r.runID
	repo := r.runRepo
	reviewOf, useRules := r.reviewOf, r.useRules
	var reviewText string
	openCodeCtx, executor := r.openCodeCtx, r.runExecutor
	r.mu.Unlock()
	if runID != "" {
		ctx = manager.WithRunID(ctx, runID)
	}
	if runID != "" && repo != "" && r.handler.RunGit != nil {
		run := &agentsession.Run{ID: runID, SessionID: r.session.ID, Repository: repo}
		var err error
		if reviewOf != "" {
			if _, err = r.handler.RunGit.CheckAccess(ctx, r.session.UserID, r.session.ID, repo); err == nil {
				reviewText, err = r.reviewPrompt(ctx, reviewOf, repo, text)
			}
		} else {
			err = r.handler.RunGit.Before(ctx, r.session.UserID, run)
		}
		if err == nil && useRules && reviewOf == "" {
			var rules string
			rules, err = r.handler.RunGit.Instructions(ctx, r.session.UserID, run)
			if err == nil && rules != "" {
				source, _, _ := strings.Cut(rules, "\n")
				r.onEvent(acpclient.Event{Type: "repo_rules", Text: source})
				ctx = manager.WithRepositoryRules(ctx, rules)
			}
		}
		if err == nil && reviewOf == "" {
			// Only start work if the snapshot can be reloaded at delivery.
			if saveErr := r.handler.Store.SaveRunGit(ctx, runID, run.Git); saveErr != nil {
				err = errors.New("could not save the Git baseline")
			}
		}
		if err != nil {
			msg := err.Error()
			r.persist(agentsession.RoleEvent, msg, map[string]string{"type": "error"})
			r.broadcast(streamOut{Type: "error", Message: msg, RunID: runID, RunStatus: "failed"})
			r.finishTrackedRun(ctx, "failed", "")
			return err
		}
		promptText = agentsession.ModelPrompt(text, repo)
	}

	var stop acp.StopReason
	var err error
	r.mu.Lock()
	interrupted := r.interrupting
	r.mu.Unlock()
	jobInspect, _ := ctx.Value(inspectionKey{}).(*inspection)
	if interrupted {
		stop = acp.StopReasonCancelled
	} else if jobInspect != nil {
		defer r.handler.Hub.ReleaseAgent(r.session.ID)
		var input string
		inspectCtx, stopInspect := context.WithCancel(ctx)
		r.mu.Lock()
		r.inspectCancel = stopInspect
		if r.interrupting {
			stopInspect()
		}
		r.mu.Unlock()
		input, err = r.inspect(inspectCtx, jobInspect)
		stopInspect()
		r.mu.Lock()
		r.inspectCancel = nil
		if r.interrupting {
			err = context.Canceled
		}
		r.mu.Unlock()
		if err == nil {
			stop, err = r.acp.PromptInRepository(ctx, r.session.ID, input, "")
		}
	} else if reviewOf != "" {
		stop, err = r.acp.PromptReview(ctx, r.session.ID, reviewText, executor)
	} else if openCodeCtx != nil {
		turnCtx, cancel := context.WithCancel(openCodeCtx)
		defer cancel()
		stopCancel := context.AfterFunc(ctx, cancel)
		defer stopCancel()
		stop, err = r.promptOpenCode(turnCtx, runID, repo, promptText, executor, job)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if errors.Is(openCodeCtx.Err(), context.Canceled) {
			stop, err = acp.StopReasonCancelled, nil
		}
	} else if executor != "" {
		stop, err = r.promptSystemService(ctx, runID, repo, promptText, executor, job)
	} else {
		stop, err = r.acp.PromptInRepository(ctx, r.session.ID, promptText, repo)
	}
	r.mu.Lock()
	if r.interrupting {
		stop, err = acp.StopReasonCancelled, nil
	}
	r.mu.Unlock()
	if err != nil {
		r.flushThought()
		// Client wait ended (timeout / cancel / transport); stop the in-process
		// agent so the next turn does not collide with leftover work.
		r.cancelTurn()
		msg := turnErrorMessage(err)
		r.mu.Lock()
		progress := r.takeProgressLocked()
		r.mu.Unlock()
		r.persist(agentsession.RoleEvent, msg, map[string]string{"type": "error", "progress": progress})
		status := "failed"
		if isDeadlineExceeded(err) || errors.Is(err, context.Canceled) {
			status = "interrupted"
		}
		r.finishTrackedRun(context.WithoutCancel(ctx), status, "")
		r.broadcast(streamOut{Type: "error", Message: msg, RunID: runID, RunStatus: status})
		return err
	}
	r.flushThought()
	r.mu.Lock()
	assistant, meta := assistantReply(r.reply.String(), r.answerStart, string(stop))
	r.mu.Unlock()
	r.persist(agentsession.RoleAssistant, assistant, meta)
	r.notifyTurnDone()
	r.finishTrackedRun(ctx, replyStatus(assistant, meta), string(stop))
	if jobInspect != nil {
		jobInspect.status = "review"
		if stop == acp.StopReasonCancelled {
			jobInspect.status = "cancelled"
		} else if run, e := r.handler.Store.GetRun(ctx, r.session.UserID, runID); e == nil && run.Status == "finished" && jobInspect.report.Confirms(jobInspect.task.Kind) {
			jobInspect.status = "finished"
		}
	}
	return nil
}

// Use the same public answer boundary as the transcript. FinishRun may
// additionally mark a complete answer for review due to unresolved tools.
func replyStatus(reply string, meta map[string]any) string {
	if stop := meta["stopReason"]; stop == "cancelled" || stop == "refusal" {
		return "cancelled"
	}
	start, _ := meta["answerStart"].(int)
	if reply == "(no response)" || start >= utf8.RuneCountInString(reply) {
		return "review"
	}
	return "finished"
}

// Keep the full reply for model replay and older clients. Mark the start of
// the post-tool answer in code points so web history can fold progress text.
func assistantReply(raw string, start int, stop string) (string, map[string]any) {
	meta := map[string]any{"type": "assistant", "stopReason": stop}
	reply := strings.TrimSpace(raw)
	if reply == "" {
		return "(no response)", meta
	}
	if start > 0 && start <= len(raw) {
		answer := strings.TrimSpace(raw[start:])
		if answer != reply {
			meta["answerStart"] = utf8.RuneCountInString(reply[:len(reply)-len(answer)])
		}
	}
	return reply, meta
}

// finishTurn clears busy state and optionally starts a queued turn. A pending
// /clear takes the turn slot instead: the runner stays busy across the reset
// and reset() calls back here once the fresh runtime is up.
func (r *runner) finishTurn() {
	r.mu.Lock()
	r.reply.Reset()
	r.answerStart = 0
	r.thought.Reset()
	r.thinkAt = time.Time{}
	// Reserve the workspace through validation. A bad repository in one
	// entry must not block every later prompt or let a new turn overtake it.
	for {
		if r.clearPending {
			r.clearPending = false
			r.mu.Unlock()
			go r.reset()
			return
		}
		r.busy = len(r.pending) > 0
		if !r.busy {
			r.mu.Unlock()
			break
		}
		next := r.pending[0]
		r.pending = r.pending[1:]
		r.queueVer++
		r.mu.Unlock()

		run, err := r.beginTrackedRun(r.ctx, next.Text, next.Repository, next.RetryOf, next.Meta)
		if err != nil {
			r.broadcast(streamOut{Type: "queue_failed", Event: next, Message: err.Error()})
			r.mu.Lock()
			continue
		}
		r.mu.Lock()
		r.beginTurnLocked(run.Prompt)
		r.mu.Unlock()
		break
	}
	// Post-`done` snapshot: if a queued turn began, busy is already true again
	// and clients must not flip back to idle.
	r.broadcast(r.snapshot())
}

// autoResolve answers a permission request from the chat's permission mode.
// Interactive questions are never auto-answered: their options are the answer
// choices. ModeDecide runs automode.Resolve (L3 HardDeny, L2 confirm,
// classifier); SoftDeny escalates to the interactive dialog (handled=false).
// ModeAll / ModeEdit still apply L3 PreCheck before silent-allow. When SoftDeny
// escalates, title may be rewritten with rule/reason for the UI.
func (r *runner) autoResolve(req acp.RequestPermissionRequest, reqID string, title *string) (acp.RequestPermissionResponse, bool) {
	if title == nil {
		empty := ""
		title = &empty
	}
	if isQuestionRequest(req) {
		return acp.RequestPermissionResponse{}, false
	}

	toolName := *title
	if req.ToolCall.Title != nil && strings.TrimSpace(*req.ToolCall.Title) != "" {
		toolName = *req.ToolCall.Title
	}
	kind := ""
	if req.ToolCall.Kind != nil {
		kind = string(*req.ToolCall.Kind)
	}

	if strings.HasPrefix(toolName, "browser_") && automode.RequiresConfirm(toolName) {
		if r.session != nil && r.session.Kind != "chat" {
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, true
		}
		return acp.RequestPermissionResponse{}, false
	}
	// In-process agent already escalated SoftDeny/L2 — do not re-classify for
	// interactive chats. Workers have no console operator; treat as ModeAll
	// (L3 HardDeny still applied) so Bash is not cancelled into a fake reject.
	if askHumanMeta(req) {
		if r.session == nil || r.session.Kind != "worker" {
			return acp.RequestPermissionResponse{}, false
		}
		if resp, denied := r.hardDenyPermission(req, reqID, *title, toolName); denied {
			return resp, true
		}
		return r.allowPermission(req, reqID, *title, "worker_unattended")
	}

	switch r.permMode() {
	case automode.ModeAll:
		if resp, denied := r.hardDenyPermission(req, reqID, *title, toolName); denied {
			return resp, true
		}
		return r.allowPermission(req, reqID, *title, "")
	case automode.ModeEdit:
		if resp, denied := r.hardDenyPermission(req, reqID, *title, toolName); denied {
			return resp, true
		}
		if !automode.IsWorkspaceEdit(toolName, kind) {
			return acp.RequestPermissionResponse{}, false
		}
		return r.allowPermission(req, reqID, *title, "")
	default:
		res := r.resolvePermission(req, toolName)
		if res.EvalErr != nil && r.handler.Log != nil {
			r.handler.Log.Warn("auto mode classifier failed",
				"session", r.session.ID, "tool", toolName, "err", res.EvalErr)
		}

		rule := strings.TrimSpace(res.Verdict.Rule)
		reason := strings.TrimSpace(res.Verdict.Reason)

		if res.Verdict.Decision == automode.HardDeny {
			line := rule
			if reason != "" {
				line += " — " + reason
			}
			opt := acpclient.PickReject(req.Options)
			r.persist(agentsession.RolePermission, line, agentsession.PermissionMeta{
				Type:      "permission",
				RequestID: reqID,
				Title:     *title,
				OptionID:  opt,
				Outcome:   "auto_deny",
				Options:   req.Options,
				ToolID:    reqID,
				Rule:      rule,
				Reason:    reason,
			})
			r.mu.Lock()
			resp := r.permResult(reqID, opt, opt == "")
			r.mu.Unlock()
			return resp, true
		}

		if res.AskHuman {
			if rule != "" {
				annotated := *title + " · " + rule
				if reason != "" {
					annotated += " — " + reason
				}
				*title = annotated
			}
			return acp.RequestPermissionResponse{}, false
		}

		if !res.Allowed() {
			return acp.RequestPermissionResponse{}, false
		}
		return r.allowPermission(req, reqID, *title, rule)
	}
}

func (r *runner) hardDenyPermission(req acp.RequestPermissionRequest, reqID, title, toolName string) (acp.RequestPermissionResponse, bool) {
	args := ""
	if req.ToolCall.RawInput != nil {
		if b, err := json.Marshal(req.ToolCall.RawInput); err == nil {
			args = string(b)
		}
	}
	kind := ""
	if req.ToolCall.Kind != nil {
		kind = string(*req.ToolCall.Kind)
	}
	v, ok := automode.PreCheck(automode.Request{
		Name:  toolName,
		Title: title,
		Kind:  kind,
		Args:  args,
	})
	if !ok || v.Decision != automode.HardDeny {
		return acp.RequestPermissionResponse{}, false
	}
	rule := strings.TrimSpace(v.Rule)
	reason := strings.TrimSpace(v.Reason)
	line := rule
	if reason != "" {
		line += " — " + reason
	}
	opt := acpclient.PickReject(req.Options)
	r.persist(agentsession.RolePermission, line, agentsession.PermissionMeta{
		Type:      "permission",
		RequestID: reqID,
		Title:     title,
		OptionID:  opt,
		Outcome:   "auto_deny",
		Options:   req.Options,
		ToolID:    reqID,
		Rule:      rule,
		Reason:    reason,
	})
	r.mu.Lock()
	resp := r.permResult(reqID, opt, opt == "")
	r.mu.Unlock()
	return resp, true
}

func (r *runner) allowPermission(req acp.RequestPermissionRequest, reqID, title, rule string) (acp.RequestPermissionResponse, bool) {
	opt := acpclient.PickOrdinaryAllow(req.Options)
	if opt == "" {
		return acp.RequestPermissionResponse{}, false
	}
	label := permissionOptionLabel(req.Options, opt)
	if rule != "" {
		label = "自动审核通过 · " + rule
	}
	r.persist(agentsession.RolePermission, label, agentsession.PermissionMeta{
		Type:      "permission",
		RequestID: reqID,
		Title:     title,
		OptionID:  opt,
		Outcome:   "auto",
		Options:   req.Options,
		ToolID:    reqID,
		Rule:      rule,
	})
	r.mu.Lock()
	resp := r.permResult(reqID, opt, false)
	r.mu.Unlock()
	return resp, true
}

func askHumanMeta(req acp.RequestPermissionRequest) bool {
	v, _ := req.Meta[sysagent.PermissionMetaAskHumanKey].(bool)
	return v
}

func multiSelectMeta(req acp.RequestPermissionRequest) bool {
	v, _ := req.Meta[sysagent.PermissionMetaMultiSelectKey].(bool)
	return v
}

// resolvePermission builds the classifier request and runs automode.Resolve.
func (r *runner) resolvePermission(req acp.RequestPermissionRequest, title string) automode.Resolution {
	args := ""
	if req.ToolCall.RawInput != nil {
		if b, err := json.Marshal(req.ToolCall.RawInput); err == nil {
			args = string(b)
		}
	}
	kind := ""
	if req.ToolCall.Kind != nil {
		kind = string(*req.ToolCall.Kind)
	}
	options := make([]string, 0, len(req.Options))
	for _, o := range req.Options {
		options = append(options, o.Name)
	}
	return automode.Resolve(r.ctx, r.handler.AutoMode, automode.Request{
		Name:       title,
		Title:      title,
		Kind:       kind,
		Args:       args,
		Options:    options,
		UserDigest: r.recentDigest(),
	})
}

// isQuestionRequest reports whether the request is an interactive question or
// plan approval rather than a tool action. The in-process agent marks these
// with a meta field because their titles carry the question text.
func isQuestionRequest(req acp.RequestPermissionRequest) bool {
	v, _ := req.Meta[sysagent.PermissionMetaKindKey].(string)
	return v == sysagent.PermissionKindQuestion
}

// recentDigest renders user/assistant turns for the classifier; tool results
// are excluded by RecentDigest so read content cannot steer the verdict.
func (r *runner) recentDigest() string {
	var digest []automode.DigestMessage
	if r.handler.Store != nil {
		if rows, err := r.handler.Store.ListModelMessages(r.ctx, r.session.ID, 200); err == nil {
			for _, m := range agentsession.AssistantHistory(rows) {
				digest = append(digest, automode.DigestMessage{Role: m.Role, Content: m.Content})
			}
		}
	}
	r.mu.Lock()
	reply := strings.TrimSpace(r.reply.String())
	r.mu.Unlock()
	if reply != "" {
		digest = append(digest, automode.DigestMessage{Role: "assistant", Content: reply})
	}
	return automode.RecentDigest(digest, 4000)
}

// Browsing history, switching tabs or locking a phone detaches the session
// stream. Give an interactive Run time to reconnect and answer its ticket.
const permissionReconnectGrace = 5 * time.Minute

func (r *runner) onPermission(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return r.waitPermission(r.ctx, req, false)
}

func (r *runner) waitPermission(ctx context.Context, req acp.RequestPermissionRequest, manual bool) (acp.RequestPermissionResponse, error) {
	reqID := string(req.ToolCall.ToolCallId)
	ch := make(chan string, 1)
	r.mu.Lock()
	r.perms[reqID] = &permWait{ch: ch, cancel: make(chan struct{})}
	r.mu.Unlock()

	title := ""
	if req.ToolCall.Title != nil {
		title = *req.ToolCall.Title
	}
	r.flushThought()

	askHuman := "请选择允许一次、在本次 Run 内记住决定，或拒绝"
	if manual {
		askHuman = "请选择允许一次或拒绝"
		if len(req.ToolCall.Locations) > 0 {
			title = "OpenCode · " + title + " · " + req.ToolCall.Locations[0].Path
		}
		if resp, denied := r.hardDenyPermission(req, reqID, title, title); denied {
			return resp, nil
		}
	} else if resp, handled := r.autoResolve(req, reqID, &title); handled {
		return resp, nil
	}

	var preview any
	if manual {
		preview = req.ToolCall.RawInput
	}
	r.markRunApproval(true)
	r.persist(agentsession.RolePermission, title, agentsession.PermissionMeta{
		Type:      "permission",
		RequestID: reqID,
		Title:     title,
		Outcome:   "requested",
		Options:   req.Options,
		ToolID:    reqID,
	})

	ticketID := ""
	if r.handler.Tickets != nil && r.session.AssistantID != "" {
		t, err := r.handler.Tickets.Create(r.ctx, r.session.UserID, assistticket.CreateInput{
			AssistantID:    r.session.AssistantID,
			SessionID:      r.session.ID,
			Kind:           assistticket.KindPermission,
			Title:          "需要确认：" + title,
			Reason:         "工具权限请求",
			ContextSummary: title,
			AskHuman:       askHuman,
			Payload: map[string]any{
				"runId":     r.runID,
				"requestId": reqID,
				"options":   req.Options,
				"toolTitle": title,
				"input":     preview,
			},
		})
		if err == nil {
			ticketID = t.ID
		}
	}
	if manual && ticketID == "" {
		r.cancelPermission(reqID, title, req.Options)
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
	}
	multi := multiSelectMeta(req)
	r.mu.Lock()
	if pw := r.perms[reqID]; pw != nil {
		pw.title = title
		pw.input = preview
		pw.options = req.Options
		pw.ticketID = ticketID
		pw.multiSelect = multi
	}
	canReconnect := ticketID != "" && r.runID != "" && r.session.Kind != "worker"
	r.mu.Unlock()
	r.broadcast(streamOut{
		Type:        "permission_request",
		Event:       preview,
		RequestID:   reqID,
		Title:       title,
		Options:     req.Options,
		TicketID:    ticketID,
		MultiSelect: multi,
	})
	r.notifyPermission(title)
	// ticketID is captured here: answerPermission may delete the wait record
	// before the select below observes the option.

	var detachedAt time.Time
	for {
		r.mu.Lock()
		connected := len(r.clients) > 0
		waiting := r.perms[reqID] != nil
		r.mu.Unlock()
		if connected {
			detachedAt = time.Time{}
		} else if detachedAt.IsZero() {
			detachedAt = time.Now()
		}
		if waiting && !connected && (!canReconnect || time.Since(detachedAt) >= permissionReconnectGrace) && !r.userHasPush() {
			r.cancelPermission(reqID, title, req.Options)
			r.mu.Lock()
			resp := r.permResult(reqID, "", true)
			r.mu.Unlock()
			return resp, nil
		}
		select {
		case opt := <-ch:
			label := permissionOptionLabel(req.Options, opt)
			r.persist(agentsession.RolePermission, label, agentsession.PermissionMeta{
				Type:      "permission",
				RequestID: reqID,
				Title:     title,
				OptionID:  opt,
				Outcome:   "selected",
				Options:   req.Options,
				ToolID:    reqID,
			})
			r.markRunApproval(false)
			r.mu.Lock()
			resp := r.permResult(reqID, opt, false)
			r.mu.Unlock()
			r.broadcast(streamOut{
				Type: "permission_resolved", RequestID: reqID, TicketID: ticketID,
				Title: title, Message: opt,
			})
			return resp, nil
		case <-time.After(300 * time.Millisecond):
			// Re-check whether a client is still connected (or push can cover).
		case <-r.permCancel(reqID):
			r.cancelPermission(reqID, title, req.Options)
			r.mu.Lock()
			resp := r.permResult(reqID, "", true)
			r.mu.Unlock()
			return resp, nil
		case <-ctx.Done():
			r.cancelPermission(reqID, title, req.Options)
			r.mu.Lock()
			resp := r.permResult(reqID, "", true)
			r.mu.Unlock()
			return resp, nil
		}
	}
}

// cancelPermission records a permission as cancelled and removes the wait channel.
// Must be called WITHOUT r.mu held.
func (r *runner) cancelPermission(reqID, title string, options any) {
	r.persist(agentsession.RolePermission, title+" · cancelled", agentsession.PermissionMeta{
		Type:      "permission",
		RequestID: reqID,
		Title:     title,
		Outcome:   "cancelled",
		Options:   options,
		ToolID:    reqID,
	})
	r.mu.Lock()
	pw := r.perms[reqID]
	ticketID := ""
	if pw != nil {
		ticketID = pw.ticketID
	}
	delete(r.perms, reqID)
	r.mu.Unlock()
	r.markRunApproval(false)
	r.broadcast(streamOut{
		Type: "permission_resolved", RequestID: reqID, TicketID: ticketID, Title: title,
	})
	r.cancelTicket(ticketID)
}

// cancelTicket closes the assist ticket behind an abandoned permission request
// so the console todo list never keeps an item nobody can act on.
func (r *runner) cancelTicket(ticketID string) {
	if ticketID == "" || r.handler.Tickets == nil {
		return
	}
	// The runner ctx may already be done (shutdown, session delete), but the
	// ticket should still be closed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	if _, err := r.handler.Tickets.Cancel(ctx, ticketID, "权限请求已取消"); err != nil && r.handler.Log != nil {
		r.handler.Log.Warn("cancel assist ticket", "ticket", ticketID, "err", err)
	}
}

func (r *runner) userHasPush() bool {
	if r.handler == nil || r.handler.Push == nil || r.session == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 2*time.Second)
	defer cancel()
	return r.handler.Push.HasSubscription(ctx, r.session.UserID)
}

func (r *runner) notifyPermission(toolTitle string) {
	if r.handler == nil || r.handler.Push == nil || r.session == nil {
		return
	}
	title := "需要确认"
	body := strings.TrimSpace(toolTitle)
	if body == "" {
		body = "助手请求权限"
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	r.handler.Push.Notify(ctx, r.session.UserID, webpush.Payload{
		Type:  "permission",
		Title: title,
		Body:  body,
		URL:   webpush.SessionURL(r.session.AssistantID, r.session.ID),
	})
}

func (r *runner) notifyTurnDone() {
	if r.handler == nil || r.handler.Push == nil || r.session == nil {
		return
	}
	sessTitle := webpush.TruncateTitle(r.session.Title, 48)
	body := "回合已完成"
	if sessTitle != "" {
		body = sessTitle + " · 回合已完成"
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	r.handler.Push.Notify(ctx, r.session.UserID, webpush.Payload{
		Type:  "turn_done",
		Title: "会话完成",
		Body:  body,
		URL:   webpush.SessionURL(r.session.AssistantID, r.session.ID),
	})
}

// permCancel returns the /clear abandonment channel for a pending permission
// request. A missing entry yields nil (a channel that never fires), which is
// exactly the "no dialog to cancel" semantics the select needs.
func (r *runner) permCancel(reqID string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pw := r.perms[reqID]; pw != nil {
		return pw.cancel
	}
	return nil
}

// permResult builds the response from the map and removes the entry.
// Must be called WITH r.mu held.
func (r *runner) permResult(reqID, optionID string, cancelled bool) acp.RequestPermissionResponse {
	delete(r.perms, reqID)
	if cancelled {
		return acp.RequestPermissionResponse{
			Outcome: acp.RequestPermissionOutcome{
				Cancelled: &acp.RequestPermissionOutcomeCancelled{},
			},
		}
	}
	return acp.RequestPermissionResponse{
		Outcome: acp.RequestPermissionOutcome{
			Selected: &acp.RequestPermissionOutcomeSelected{
				OptionId: acp.PermissionOptionId(optionID),
			},
		},
	}
}

// answerPermission delivers the user's choice to the waiting permission handler.
func (r *runner) answerPermission(requestID, optionID string) {
	r.mu.Lock()
	pw := r.perms[requestID]
	if pw != nil {
		delete(r.perms, requestID)
	}
	r.mu.Unlock()
	if pw != nil {
		select {
		case pw.ch <- optionID:
		default:
		}
	}
	r.resolveTicketForAnswer(pw, optionID)
}

// resolveTicketForAnswer closes the assist ticket behind an answered permission
// request. The browser also resolves it over HTTP, but the runner is the
// authority on the decision: a dropped request (tab closed right after the
// click) must not leave the ticket pending with nobody left to answer it.
func (r *runner) resolveTicketForAnswer(pw *permWait, optionID string) {
	if pw == nil || pw.ticketID == "" || r.handler.Tickets == nil {
		return
	}
	resolution := assistticket.ResAllowOnce
	if optionRejects(pw.options, optionID) {
		resolution = assistticket.ResReject
	}
	note := permissionOptionLabel(pw.options, optionID)
	if note == "" {
		note = optionID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	if _, err := r.handler.Tickets.Resolve(ctx, pw.ticketID, resolution, note); err != nil && r.handler.Log != nil {
		r.handler.Log.Warn("resolve assist ticket", "ticket", pw.ticketID, "err", err)
	}
}

// optionRejects reports whether optionID is one of the request's reject
// options, falling back to the option id when they are not ACP options.
// Comma-joined multi-select ids reject if any part rejects.
func optionRejects(options any, optionID string) bool {
	if strings.Contains(optionID, ",") {
		for _, part := range strings.Split(optionID, ",") {
			if optionRejects(options, strings.TrimSpace(part)) {
				return true
			}
		}
		return false
	}
	opts, ok := options.([]acp.PermissionOption)
	if !ok {
		return strings.Contains(optionID, "reject")
	}
	for _, o := range opts {
		if string(o.OptionId) != optionID {
			continue
		}
		return o.Kind == acp.PermissionOptionKindRejectOnce ||
			o.Kind == acp.PermissionOptionKindRejectAlways
	}
	return strings.Contains(optionID, "reject")
}

// permissionOptionLabel resolves an ACP option id to its user-facing name so
// transcript rows show "继续用代理" instead of "opt-0". Comma-joined multi-select
// ids become a joined label list.
func permissionOptionLabel(options any, optionID string) string {
	if optionID == "" {
		return ""
	}
	if strings.Contains(optionID, ",") {
		parts := strings.Split(optionID, ",")
		labels := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			labels = append(labels, permissionOptionLabel(options, part))
		}
		return strings.Join(labels, ", ")
	}
	opts, ok := options.([]acp.PermissionOption)
	if ok {
		for _, o := range opts {
			if string(o.OptionId) != optionID {
				continue
			}
			if name := strings.TrimSpace(o.Name); name != "" {
				return name
			}
			break
		}
	}
	return optionID
}

// cancelTurn cancels the in-progress ACP prompt.
func (r *runner) cancelTurn() {
	r.mu.Lock()
	cancel := r.openCodeCancel
	if r.inspectCancel != nil {
		cancel = r.inspectCancel
	}
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		return
	}
	_ = r.acp.Cancel(r.ctx, r.session.ID)
}

func (r *runner) permMode() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session != nil && r.session.Kind == "worker" {
		// Project workers run without a live console client. ModeDecide would
		// escalate L2 tools (Bash) to a human prompt and then cancel →
		// "Permission rejected by user.", blocking implementer/tester work.
		// ModeAll still applies L3 HardDeny via PreCheck.
		return automode.ModeAll
	}
	return automode.NormalizeMode(r.mode)
}

// setPermMode selects how tool calls are approved for this chat.
func (r *runner) setPermMode(mode string) {
	if r.session != nil && r.session.Kind == "worker" {
		mode = automode.ModeAll
	} else {
		mode = automode.NormalizeMode(mode)
	}
	r.mu.Lock()
	r.mode = mode
	rt := r.rt
	r.mu.Unlock()
	if rt != nil {
		rt.SetPermMode(mode)
	}
}

// defaultPermMode is the starting approval policy for a new runner.
func defaultPermMode(sess *agentsession.Session) string {
	if sess != nil && sess.Kind == "worker" {
		return automode.ModeAll
	}
	return automode.ModeDecide
}

// ──────────────────────────────────────────────────────────────────────
// Handler helper: manage runners map
// ──────────────────────────────────────────────────────────────────────

func (h *Handler) getRunner(id string) *runner {
	h.runnersMu.RLock()
	defer h.runnersMu.RUnlock()
	if h.runners == nil {
		return nil
	}
	return h.runners[id]
}

func (h *Handler) setRunner(id string, r *runner) {
	h.runnersMu.Lock()
	if h.runners == nil {
		h.runners = make(map[string]*runner)
	}
	h.runners[id] = r
	h.runnersMu.Unlock()
}

func (h *Handler) deleteRunner(id string) {
	h.runnersMu.Lock()
	r := h.runners[id]
	delete(h.runners, id)
	h.runnersMu.Unlock()
	if r != nil && r.cancel != nil {
		r.cancel()
	}
}

// runnerFor returns the runner for sess, creating one if necessary.
func (h *Handler) runnerFor(sess *agentsession.Session, user *storage.User) (*runner, error) {
	h.runnersMu.Lock()
	defer h.runnersMu.Unlock()

	if h.runners == nil {
		h.runners = make(map[string]*runner)
	}

	profile := h.profileFor(context.Background(), user, sess)

	if r, ok := h.runners[sess.ID]; ok {
		if rt, ok := h.ACP.Get(sess.ID); ok && rt == r.rt && rt.Profile == profile {
			if sess.Kind == "worker" {
				r.setPermMode(automode.ModeAll)
			}
			return r, nil
		}
		// Runtime gone or wrong persona; tear down and recreate.
		if r.cancel != nil {
			r.cancel()
		}
		delete(h.runners, sess.ID)
		if rt, ok := h.ACP.Get(sess.ID); ok && rt.Profile != profile {
			h.ACP.Stop(sess.ID)
		}
	} else if rt, ok := h.ACP.Get(sess.ID); ok && rt.Profile != profile {
		h.ACP.Stop(sess.ID)
	}

	provMeta, found := providers.ByID(h.ACP.Providers(), sess.ProviderID)
	if !found || !provMeta.Enabled {
		return nil, fmt.Errorf("unknown provider %q", sess.ProviderID)
	}
	if providers.NeedsSandbox(provMeta) && sess.SandboxID == "" {
		return nil, fmt.Errorf("agent runtime not running")
	}

	actor := manager.Actor{
		Username: user.Username,
		Role:     string(user.Role),
		APIKey:   user.APIKey,
	}

	rt, startErr := h.ACP.Start(context.Background(), sess.ID, sess.SandboxID, sess.ProviderID, manager.StartOpts{
		Actor:       actor,
		AssistantID: sess.AssistantID,
		Project:     h.projectStart(context.Background(), user, sess, profile),
	})
	if startErr != nil {
		if existing, ok := h.ACP.Get(sess.ID); ok {
			rt = existing
			profile = existing.Profile
		} else {
			return nil, fmt.Errorf("start agent: %w", startErr)
		}
	}
	if rt == nil {
		return nil, fmt.Errorf("agent runtime not available")
	}

	ctx, cancel := context.WithCancel(context.Background())
	mode := defaultPermMode(sess)
	r := &runner{
		handler: h,
		session: sess,
		acp:     h.ACP,
		rt:      rt,
		actor:   actor,
		profile: profile,
		ctx:     ctx,
		cancel:  cancel,
		clients: make(map[*streamClient]struct{}),
		mode:    mode,
		perms:   make(map[string]*permWait),
	}
	rt.SetEventHandler(r.onEvent)
	rt.SetPermissionHandler(r.onPermission)
	rt.SetPermMode(mode)
	h.runners[sess.ID] = r
	return r, nil
}

// unwrapPromptErr peels ACP JSON-RPC Internal error wrappers so the chat UI
// sees the actionable message (e.g. LLM not configured) instead of raw JSON.
func unwrapPromptErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, sysagent.ErrLLMNotConfigured) {
		return sysagent.ErrLLMNotConfigured.Error()
	}
	if errors.Is(err, sysagent.ErrFreeQuotaExceeded) {
		return sysagent.ErrFreeQuotaExceeded.Error()
	}
	if errors.Is(err, sysagent.ErrInstallAuthFailed) {
		return sysagent.ErrInstallAuthFailed.Error()
	}
	var re *acp.RequestError
	if errors.As(err, &re) && re != nil {
		switch data := re.Data.(type) {
		case map[string]any:
			if s, ok := data["error"].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
			if s, ok := data["details"].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		case string:
			if strings.TrimSpace(data) != "" {
				return data
			}
		}
	}
	msg := err.Error()
	// Last resort: parse a marshalled RequestError string.
	var parsed struct {
		Data struct {
			Error string `json:"error"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(msg), &parsed) == nil && strings.TrimSpace(parsed.Data.Error) != "" {
		return parsed.Data.Error
	}
	return msg
}
