package agentapi

import (
	"context"
	"errors"
	"path"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/rungit"
)

func (r *runner) activeRunID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runID
}

func (r *runner) setActiveRun(run *agentsession.Run) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.openCodeCancel != nil {
		r.openCodeCancel()
		r.openCodeCtx, r.openCodeCancel = nil, nil
	}
	if run == nil {
		r.runID = ""
		r.runRepo = ""
		r.runExecutor = ""
		return
	}
	r.runExecutor = run.Executor
	if run.Executor != "" {
		r.openCodeCtx, r.openCodeCancel = context.WithTimeout(r.ctx, turnTimeout)
	}
	r.runID = run.ID
	r.runRepo = run.Repository
}

func (r *runner) clearActiveRun() {
	r.setActiveRun(nil)
}

// beginTrackedRun creates a persistent Run (and its user message) for a prompt.
func (r *runner) beginTrackedRun(ctx context.Context, text, repo, retryOf string, meta any) (*agentsession.Run, error) {
	if r.handler == nil || r.handler.Store == nil || r.session == nil {
		return nil, errors.New("session store unavailable")
	}
	repo = strings.TrimSpace(repo)
	retryOf = strings.TrimSpace(retryOf)
	if repo != "" && (r.handler.RunGit == nil || !rungit.ValidRepository(repo)) {
		return nil, errors.New("invalid workspace repository")
	}
	if retryOf != "" {
		prev, err := r.handler.Store.GetRun(ctx, r.session.UserID, retryOf)
		if err != nil {
			return nil, err
		}
		text, repo = prev.Prompt, prev.Repository
		// The persisted Run controls retry routing, including requests from older clients.
		retryMeta := map[string]string{"type": "user"}
		if prev.Display != "" {
			retryMeta["display"] = prev.Display
		}
		if prev.Executor != "" {
			if !opencode.Valid(prev.Executor) {
				return nil, errors.New("unknown Run executor")
			}
			retryMeta["executor"] = prev.Executor
		}
		meta = retryMeta
	}
	run, err := r.handler.Store.BeginRun(ctx, r.session, text, repo, retryOf, meta)
	if err != nil {
		return nil, err
	}
	visible := run.Display
	if visible == "" {
		visible = run.Prompt
	}
	r.setActiveRun(run)
	r.broadcast(streamOut{
		Type: "event",
		Event: map[string]any{
			"type":       "run_started",
			"id":         run.ID,
			"number":     run.Number,
			"text":       visible,
			"repository": run.Repository,
			"executor":   run.Executor,
			"startedAt":  run.StartedAt,
			"retryOf":    run.RetryOf,
		},
	})
	return run, nil
}

func (r *runner) markRunApproval(waiting bool) {
	id := r.activeRunID()
	if id == "" || r.handler == nil || r.handler.Store == nil {
		return
	}
	_ = r.handler.Store.Approval(r.ctx, id, waiting)
}

func (r *runner) finishTrackedRun(ctx context.Context, status, stopReason string) {
	r.mu.Lock()
	runID := r.runID
	repo := r.runRepo
	r.mu.Unlock()
	if runID == "" || r.handler == nil || r.handler.Store == nil {
		if stopReason != "" {
			r.broadcast(streamOut{Type: "done", StopReason: stopReason})
		}
		return
	}
	var git agentsession.GitResult
	var patch []byte
	if repo != "" && r.handler.RunGit != nil {
		run := &agentsession.Run{ID: runID, SessionID: r.session.ID, Repository: repo}
		// Reload git snapshot fields from DB when present.
		if stored, err := r.handler.Store.GetRun(ctx, r.session.UserID, runID); err == nil && stored != nil {
			run.Git = stored.Git
		}
		patch = r.handler.RunGit.After(ctx, r.session.UserID, run)
		git = run.Git
	}
	actual, err := r.handler.Store.FinishRun(ctx, runID, status, git, patch)
	if err == nil && actual != "" {
		status = actual
	}
	frame := streamOut{
		Type:       "done",
		RunID:      runID,
		RunStatus:  status,
		StopReason: stopReason,
	}
	if stopReason == "" {
		frame.StopReason = "end_turn"
	}
	r.broadcast(frame)
	r.broadcast(streamOut{
		Type: "event",
		Event: map[string]any{
			"type":       "run_finished",
			"id":         runID,
			"status":     status,
			"repository": repo,
			"git":        git,
			"patchBytes": len(patch),
		},
	})
	r.clearActiveRun()
}

// OpenCode only receives this Run, with the same owner and directory as Git.
// It cannot use the platform's model gateway or another user’s subscription.
func (r *runner) promptOpenCode(ctx context.Context, runID, repo, text, executor string) (acp.StopReason, error) {
	service := r.handler.RunGit
	owner := r.session.UserID
	if r.session.Kind != "chat" || r.session.ProviderID != DefaultAssistantProvider || owner != r.actor.Username || r.session.AssistantID == "" ||
		service == nil || service.Policy == nil || service.Slots == nil || r.handler.Tickets == nil {
		return "", errors.New("OpenCode 仅适用于个人助手的交互式 Run")
	}
	cwd := "/workspace"
	if repo != "" {
		cwd = path.Join(cwd, repo)
	} else if r.rt.Cwd != "" {
		cwd = r.rt.Cwd
	}
	ctx = authz.WithActor(ctx, r.actor.Authz())
	p, err := service.Policy(ctx, owner, r.session.ID)
	if err != nil || p == nil || !p.Capabilities.Shell || !policy.CheckDirectory(p, cwd, "readwrite").Allowed ||
		(p.NetworkTier != policy.NetworkDevSites && p.NetworkTier != policy.NetworkAll) {
		return "", errors.New("OpenCode 需要助手启用 Shell、工作区读写和开发站点网络权限")
	}
	sb, err := service.Slots.EnsureAgent(ctx, owner)
	if err != nil || sb == nil {
		return "", errors.New("OpenCode 工作区暂时不可用")
	}
	return r.acp.PromptOpenCode(ctx, r.actor, sb.ID, runID, cwd, text, executor, r.handler.OpenCode, r.onEvent, func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		return r.waitPermission(ctx, req, true)
	})
}
