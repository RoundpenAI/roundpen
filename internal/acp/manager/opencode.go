package manager

import (
	"context"
	"errors"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/authz"
)

// PromptOpenCode runs an isolated ACP session. It shares the global concurrency
// limit but never seeds history or inherits credentials from the System Agent.
func (m *Manager) PromptOpenCode(ctx context.Context, actor Actor, sandboxID, runID, cwd, text, executor string, accounts *opencode.Accounts,
	event func(acpclient.Event), permission func(acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)) (acp.StopReason, error) {
	select {
	case m.gate <- struct{}{}:
		defer func() { <-m.gate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	ctx = authz.WithActor(ctx, actor.Authz())
	provider, model, err := opencode.Prepare(ctx, m.sandboxes, sandboxID, cwd, executor)
	if err != nil {
		return "", err
	}
	var prelude string
	if provider.ID == opencode.GoID {
		key, u, err := accounts.Check(ctx, actor.Username)
		if err != nil {
			return "", err
		}
		if u.Limited() {
			return "", opencode.ErrLimit
		}
		prelude = key + "\n"
	}
	workspace := &opencode.Workspace{Manager: m.sandboxes, Cwd: cwd}
	child := New(m.log, workspace, []providers.Provider{provider}, SysDeps{})
	rt, err := child.Start(ctx, runID, sandboxID, provider.ID, StartOpts{
		Actor: actor, Project: ProjectStart{Cwd: cwd}, expectedModel: model, stdinPrelude: prelude,
	})
	if err != nil {
		m.log.Warn("OpenCode startup failed", "run", runID, "model", model)
		return "", errors.New("OpenCode 无法启动或未能确认所选模型，已停止")
	}
	defer child.Stop(runID)
	rt.SetEventHandler(event)
	rt.SetPermissionHandler(workspace.Confirm(permission))
	defer rt.SetEventHandler(nil)
	defer rt.SetPermissionHandler(nil)
	event(acpclient.Event{Type: "executor_model", Text: strings.TrimPrefix(model, provider.ID+"/")})
	stop, err := child.Prompt(ctx, runID, text)
	if ctx.Err() != nil {
		_ = child.Cancel(context.WithoutCancel(ctx), runID)
		return "", ctx.Err()
	}
	if err != nil {
		m.log.Warn("OpenCode prompt failed", "run", runID, "model", model)
		if provider.ID == opencode.GoID {
			return "", errors.New("OpenCode Go 请求失败，请检查订阅额度和工作区模型权限")
		}
		return "", errors.New("OpenCode 免费模型请求失败，可能已限流或下线，请稍后重试")
	}
	return stop, nil
}
