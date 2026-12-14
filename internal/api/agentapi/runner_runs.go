package agentapi

import (
	"context"
	"errors"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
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
	if run == nil {
		r.runID = ""
		r.runRepo = ""
		return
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
		if prev.Display != "" {
			meta = map[string]any{"type": "user", "display": prev.Display}
		}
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
