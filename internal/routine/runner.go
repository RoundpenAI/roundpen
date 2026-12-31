package routine

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

// SessionStarter opens the execution session for one run.
type SessionStarter interface {
	StartRoutine(ctx context.Context, user *storage.User, assistantID, title, runKey, autonomy string, tokenBudget int) (sessionID string, err error)
	ResumeRoutine(ctx context.Context, user *storage.User, sessionID, runKey, autonomy string, tokenBudget int) error
}

// Prompter sends a turn to a live session.
type Prompter interface {
	Prompt(ctx context.Context, sessionID, text string) (acp.StopReason, error)
	Cancel(ctx context.Context, sessionID string) error
}

// UserLookup loads the account a run acts as.
type UserLookup interface {
	GetByUsername(ctx context.Context, username string) (*storage.User, error)
}

// EnvReady makes sure the user's agent and browser slots are up.
// EnsureAgentJob is preferred for routines when implemented so long jobs do not
// block the interactive agent slot; otherwise EnsureAgent is used.
type EnvReady interface {
	EnsureAgent(ctx context.Context, userID string) (*sandbox.Sandbox, error)
	EnsureBrowser(ctx context.Context, userID string) (*userenv.BrowserTarget, error)
}

// AgentJobReady is an optional EnvReady extension for the dedicated job slot.
type AgentJobReady interface {
	EnsureAgentJob(ctx context.Context, userID string) (*sandbox.Sandbox, error)
}

// Runner claims due routines and executes them.
type Runner struct {
	// FinishRun may enqueue the next segment before the current CLI exits.
	// Wait for its final token accounting and tracked Run to be committed.
	finishing  sync.Map // run ID -> chan struct{}
	Store      *Store
	Users      UserLookup
	Assistants *assistant.Store
	Envs       EnvReady
	Starter    SessionStarter
	ACP        Prompter
	// External handles explicitly selected personal executors. A selection
	// error must never trigger a second prompt through the platform model.
	External func(context.Context, *storage.User, Claim, string, string) (bool, error)
	Sessions *agentsession.Store
	Notify   func(ctx context.Context, assistantID, text string) error
	Log      *slog.Logger
	Tick     time.Duration
	// BudgetLimit caps a run's wall clock in tests. Zero uses the routine's max duration.
	BudgetLimit time.Duration
	// WaitLimit is how long a confirm gate may sit. Zero means 24 hours.
	WaitLimit time.Duration
}

// Loop polls until ctx is cancelled.
func (r *Runner) Loop(ctx context.Context) {
	tick := r.Tick
	if tick <= 0 {
		tick = 15 * time.Second
	}
	timer := time.NewTicker(tick)
	defer timer.Stop()
	r.TickOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			r.TickOnce(ctx)
		}
	}
}

// TickOnce claims due routines, retries crashed claims, and fails confirms that waited too long.
func (r *Runner) TickOnce(ctx context.Context) {
	if r == nil || r.Store == nil {
		return
	}
	claims, err := r.Store.ClaimDue(ctx, 4)
	if err != nil {
		r.log().Error("claim routines", "err", err)
	}
	for _, c := range claims {
		go r.execute(ctx, c)
	}
	r.retryQueued(ctx)
	r.sweepWaiting(ctx)
}

// retryQueued restarts claims that were taken but never started, which happens
// when the process dies after ClaimDue and before MarkRunning.
func (r *Runner) retryQueued(ctx context.Context) {
	orphans, err := r.Store.ListOrphanQueued(ctx, time.Now().Add(-time.Minute))
	if err != nil {
		r.log().Error("list queued routines", "err", err)
		return
	}
	for _, rn := range orphans {
		rt, _, err := r.Store.Get(ctx, rn.UserID, rn.RoutineID)
		if err != nil {
			continue
		}
		go r.execute(ctx, Claim{Routine: *rt, Run: rn})
	}
}

func (r *Runner) execute(ctx context.Context, c Claim) {
	rn, ok, err := r.Store.MarkRunning(ctx, c.Run.ID)
	if err != nil || !ok {
		if err != nil {
			r.log().Error("mark running", "run", c.Run.Key, "err", err)
		}
		return
	}
	c.Run = *rn
	if reason, pause := r.blocked(ctx, c); reason != "" {
		r.fail(ctx, c, reason, reason, pause)
		return
	}
	user, ctx, err := r.ownerContext(ctx, c)
	if err != nil {
		r.fail(ctx, c, "找不到任务所属用户", err.Error(), false)
		return
	}
	if r.Envs != nil {
		if err := r.ensureJobEnv(ctx, c.Routine.UserID); err != nil {
			r.failEnv(ctx, c, "Agent", err)
			return
		}
		if c.Routine.Autonomy == AutonomyBrowse {
			if _, err := r.Envs.EnsureBrowser(ctx, c.Routine.UserID); err != nil {
				r.failEnv(ctx, c, "浏览器", err)
				return
			}
		}
	}
	if c.Routine.MaxTokens > 0 {
		used, err := r.Store.ChainTokensUsed(ctx, c.Routine.ID)
		if err == nil && used >= c.Routine.MaxTokens {
			r.fail(ctx, c, "已达 token 预算", "", false)
			return
		}
	}
	sessionID, promptText, err := r.openSession(ctx, user, c)
	if err != nil {
		r.fail(ctx, c, "无法启动执行会话", err.Error(), false)
		return
	}
	if err := r.Store.AttachSession(ctx, c.Run.ID, sessionID); err != nil {
		r.fail(ctx, c, "无法绑定执行会话", err.Error(), false)
		return
	}
	c.Run.SessionID = sessionID
	r.prompt(ctx, user, c, sessionID, promptText, r.budget(c.Routine.MaxDurationSec))
}

func (r *Runner) ensureJobEnv(ctx context.Context, userID string) error {
	if job, ok := r.Envs.(AgentJobReady); ok {
		_, err := job.EnsureAgentJob(ctx, userID)
		return err
	}
	_, err := r.Envs.EnsureAgent(ctx, userID)
	return err
}

// openSession reuses the parent run's session for continue segments; otherwise
// creates a fresh kind=routine session.
func (r *Runner) openSession(ctx context.Context, user *storage.User, c Claim) (sessionID, promptText string, err error) {
	last, _ := r.Store.LastSuccessSummary(ctx, c.Routine.ID)
	promptText = RenderPrompt(c, last)
	budget := r.tokenBudgetRemaining(ctx, c.Routine)
	if c.Run.ContinueFrom == "" {
		title := c.Routine.Key + " " + c.Run.Key
		sessionID, err = r.Starter.StartRoutine(ctx, user, c.Routine.AssigneeAssistantID, title, c.Run.Key, c.Routine.Autonomy, budget)
		return sessionID, promptText, err
	}
	parent, err := r.Store.GetRunByID(ctx, c.Run.ContinueFrom)
	if err != nil || parent == nil || strings.TrimSpace(parent.SessionID) == "" {
		// Parent session lost — fall back to a new session.
		title := c.Routine.Key + " " + c.Run.Key
		sessionID, err = r.Starter.StartRoutine(ctx, user, c.Routine.AssigneeAssistantID, title, c.Run.Key, c.Routine.Autonomy, budget)
		return sessionID, promptText, err
	}
	sessionID = parent.SessionID
	if err := r.Starter.ResumeRoutine(ctx, user, sessionID, c.Run.Key, c.Routine.Autonomy, budget); err != nil {
		return "", "", err
	}
	promptText = RenderContinuePrompt(c, last)
	return sessionID, promptText, nil
}

// tokenBudgetRemaining is MaxTokens minus tokens already spent on the chain.
// Zero means unlimited (either no ceiling or nothing left — caller fails first).
func (r *Runner) tokenBudgetRemaining(ctx context.Context, rt Routine) int {
	if rt.MaxTokens <= 0 || r.Store == nil {
		return 0
	}
	used, err := r.Store.ChainTokensUsed(ctx, rt.ID)
	if err != nil {
		return rt.MaxTokens
	}
	left := rt.MaxTokens - used
	if left < 0 {
		return 0
	}
	return left
}

func (r *Runner) prompt(ctx context.Context, user *storage.User, c Claim, sessionID, text string, budget time.Duration) {
	done := make(chan struct{})
	r.finishing.Store(c.Run.ID, done)
	defer r.finishing.Delete(c.Run.ID)
	defer close(done)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	go r.watch(runCtx, c.Run.ID, sessionID, budget, cancel, stop)
	var handled bool
	var err error
	if r.External != nil {
		handled, err = r.External(runCtx, user, c, sessionID, text)
	}
	if err == nil && !handled {
		_, err = r.ACP.Prompt(runCtx, sessionID, text)
	}
	close(stop)
	rn, gerr := r.Store.GetRunByKey(ctx, c.Routine.UserID, c.Run.ID)
	if gerr != nil {
		r.log().Error("reload run", "run", c.Run.Key, "err", gerr)
		return
	}
	switch rn.Status {
	case RunSucceeded, RunFailed, RunCancelled:
		summary := rn.Summary
		if rn.Status == RunSucceeded && r.hasQueuedContinue(ctx, rn.RoutineID) {
			summary = summary + "（下一段继续）"
		}
		r.deliver(ctx, c, rn.Status, summary)
		return
	case RunWaitingUser:
		return
	}
	if err != nil && runCtx.Err() != nil && ctx.Err() == nil {
		r.fail(ctx, c, "超过时限", err.Error(), false)
		return
	}
	if err != nil {
		r.fail(ctx, c, "运行失败", err.Error(), false)
		return
	}
	r.fail(ctx, c, "运行结束但没有提交结果", "", false)
}

func (r *Runner) watch(ctx context.Context, runID, sessionID string, budget time.Duration, cancel context.CancelFunc, stop <-chan struct{}) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-timer.C:
			if r.ACP != nil {
				_ = r.ACP.Cancel(context.Background(), sessionID)
			}
			cancel()
			return
		case <-tick.C:
			rn, err := r.runStatus(ctx, runID)
			if err == nil && rn.Status == RunWaitingUser {
				return
			}
		}
	}
}

func (r *Runner) runStatus(ctx context.Context, runID string) (*Run, error) {
	row := r.Store.DB.QueryRowContext(ctx, `SELECT `+runCols+` FROM routine_runs WHERE id=$1`, runID)
	return scanRun(row)
}

// StartContinue kicks a FinishRun(continue=true) segment without waiting for the poller.
func (r *Runner) StartContinue(ctx context.Context, claim Claim) {
	if r == nil {
		return
	}
	go func() {
		if wait, ok := r.finishing.Load(claim.Run.ContinueFrom); ok {
			<-wait.(chan struct{})
		}
		r.execute(context.WithoutCancel(ctx), claim)
	}()
}

func (r *Runner) hasQueuedContinue(ctx context.Context, routineID string) bool {
	if r.Store == nil {
		return false
	}
	var n int
	err := r.Store.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM routine_runs
		WHERE routine_id=$1 AND status=$2 AND continue_from <> ''`,
		routineID, RunQueued).Scan(&n)
	return err == nil && n > 0
}

func (r *Runner) budget(sec int) time.Duration {
	d := time.Duration(sec) * time.Second
	if r.BudgetLimit > 0 && r.BudgetLimit < d {
		return r.BudgetLimit
	}
	if d <= 0 {
		return time.Duration(DefaultMaxDuration) * time.Second
	}
	return d
}

func (r *Runner) blocked(ctx context.Context, c Claim) (reason string, pause bool) {
	if r.Assistants == nil || c.Routine.AssigneeAssistantID == "" {
		return "负责人不在了", true
	}
	a, err := r.Assistants.Get(ctx, c.Routine.AssigneeAssistantID)
	if err != nil || a.UserID != c.Routine.UserID {
		return "负责人不在了", true
	}
	if a.Status != assistant.StatusActive {
		return "负责人已停用", true
	}
	if a.NetworkTier == assistant.NetworkNone {
		return "负责人的网络已关闭", true
	}
	if c.Routine.Autonomy == AutonomyBrowse && !a.Capabilities.Browser {
		return "负责人没有浏览器能力", true
	}
	return "", false
}

// Scheduled work has no HTTP actor. Resolve the stored owner on every entry,
// including ticket resumes, and never inherit the caller's sandbox privileges.
func (r *Runner) ownerContext(ctx context.Context, c Claim) (*storage.User, context.Context, error) {
	if r.Users == nil || c.Run.UserID == "" || c.Run.UserID != c.Routine.UserID || c.Run.RoutineID != c.Routine.ID {
		return nil, ctx, errors.New("invalid routine owner")
	}
	user, err := r.Users.GetByUsername(ctx, c.Run.UserID)
	if err != nil {
		return nil, ctx, err
	}
	if user == nil || user.Username != c.Run.UserID {
		return nil, ctx, errors.New("routine owner mismatch")
	}
	return user, authz.WithActor(ctx, authz.Actor{Username: user.Username}), nil
}

func (r *Runner) failEnv(ctx context.Context, c Claim, env string, err error) {
	summary := env + " 环境没有就绪"
	switch {
	case errors.Is(err, sandbox.ErrUnauthorized):
		summary = env + " 环境鉴权失败，无法验证任务所属用户"
	case errors.Is(err, context.DeadlineExceeded):
		summary = env + " 环境启动超时"
	}
	r.fail(ctx, c, summary, err.Error(), false)
}

func (r *Runner) fail(ctx context.Context, c Claim, summary, detail string, pause bool) {
	summary, err := r.Store.failRun(ctx, c.Run.ID, summary, detail, pause)
	if err != nil {
		r.log().Error("fail routine run", "run", c.Run.Key, "err", err)
		return
	}
	if summary != "" {
		r.deliver(ctx, c, RunFailed, summary)
	}
}

func (r *Runner) deliver(ctx context.Context, c Claim, status, summary string) {
	rt := c.Routine
	line := SummaryLine(rt.Title, status, summary)
	if r.Sessions != nil && rt.CreatedBySessionID != "" {
		meta := map[string]string{
			"type": "routine_result", "routineKey": rt.Key, "routineRunKey": c.Run.Key,
			"title": rt.Title, "status": status, "summary": summary,
		}
		if err := r.Sessions.SaveRoutineNotice(ctx, rt.UserID, rt.CreatedBySessionID, rt.CreatedByAssistantID, rt.Key, line, meta); err != nil {
			r.log().Warn("deliver routine result to source chat", "run", c.Run.Key, "err", err)
		}
	}
	if c.Routine.DeliverIM && r.Notify != nil && c.Routine.AssigneeAssistantID != "" {
		if err := r.Notify(ctx, c.Routine.AssigneeAssistantID, line); err != nil {
			_ = r.Store.SetDeliverError(ctx, c.Run.ID, err.Error())
		}
	}
}

// HandleTicket continues or fails the run parked on a resolved assist ticket.
func (r *Runner) HandleTicket(ctx context.Context, t *assistticket.Ticket) {
	if r == nil || r.Store == nil || t == nil {
		return
	}
	rn, err := r.Store.FindWaitingByTicket(ctx, t.ID)
	if err != nil {
		return
	}
	rt, _, err := r.Store.Get(ctx, rn.UserID, rn.RoutineID)
	if err != nil {
		return
	}
	c := Claim{Routine: *rt, Run: *rn}
	if t.Resolution == assistticket.ResReject {
		note := t.ResolutionNote
		if note == "" {
			note = "用户否决了这一步"
		}
		r.fail(ctx, c, note, "", false)
		return
	}
	resumed, err := r.Store.Resume(ctx, rn.ID)
	if err != nil {
		return
	}
	c.Run = *resumed
	user, ctx, err := r.ownerContext(ctx, c)
	if err != nil {
		r.fail(ctx, c, "找不到任务所属用户", err.Error(), false)
		return
	}
	if err := r.Starter.ResumeRoutine(ctx, user, rn.SessionID, rn.Key, rt.Autonomy, r.tokenBudgetRemaining(ctx, *rt)); err != nil {
		r.fail(ctx, c, "无法恢复执行会话", err.Error(), false)
		return
	}
	left := DefaultMaxDuration
	if rn.BudgetLeftSec != nil {
		left = *rn.BudgetLeftSec
	}
	note := t.ResolutionNote
	if note == "" {
		note = "可以继续"
	}
	text := "用户已确认继续。确认说明：" + note + "。不可逆动作仍然要再停一次。"
	r.prompt(ctx, user, c, rn.SessionID, text, r.budget(left))
}

func (r *Runner) sweepWaiting(ctx context.Context) {
	limit := 24 * time.Hour
	if r.WaitLimit > 0 {
		limit = r.WaitLimit
	}
	stale, err := r.Store.ListStaleWaiting(ctx, time.Now().Add(-limit))
	if err != nil {
		return
	}
	for _, rn := range stale {
		rt, _, err := r.Store.Get(ctx, rn.UserID, rn.RoutineID)
		if err != nil {
			continue
		}
		r.fail(ctx, Claim{Routine: *rt, Run: rn}, "等待确认超过 24 小时", "", false)
	}
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}
