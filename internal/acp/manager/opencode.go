package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/automode"
	"github.com/RoundpenAI/roundpen/internal/policy"
)

func (rt *Runtime) stopExternal() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.externalCancel == nil {
		return false
	}
	rt.externalCancel()
	return true
}

// OpenCodeJob is supplied by a trusted runner, never by the chat client.
// An empty RunKey is a project worker, otherwise this is a scheduled segment.
type OpenCodeJob struct {
	RoutineKey, RunKey string
	Hosts              []string
}

type OpenCodeTurn struct {
	Owner, ID, Cwd, Text, Executor string
	Accounts                       *opencode.Accounts
	Event                          func(acpclient.Event)
	Ask                            opencode.Ask
	Job                            *OpenCodeJob
}

// Workspace.Confirm additionally confines these approvals to a single
// edit of each requested project file.
func workerEdit(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	denied := acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}
	if req.ToolCall.Kind == nil || *req.ToolCall.Kind != acp.ToolKindEdit {
		return denied, nil
	}
	raw, err := json.Marshal(req.ToolCall)
	if err != nil {
		return denied, nil
	}
	if _, blocked := automode.PreCheck(automode.Request{Name: "Edit", Args: string(raw)}); blocked {
		return denied, nil
	}
	for _, opt := range req.Options {
		if opt.Kind == acp.PermissionOptionKindAllowOnce {
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: opt.OptionId}}}, nil
		}
	}
	return denied, nil
}

type freeLimitSignal struct {
	hit  atomic.Bool
	stop func()
}

func (s *freeLimitSignal) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("ROUNDPEN_OPENCODE_FREE_LIMIT")) {
		s.hit.Store(true)
		s.stop()
	}
	return len(data), nil
}

// PromptOpenCode runs the official CLI in an isolated ACP session. Only
// explicitly selected history in text and this runtime's MCP tools cross it.
func (m *Manager) PromptOpenCode(ctx context.Context, parent *Runtime, t OpenCodeTurn) (acp.StopReason, error) {
	codex := t.Executor == opencode.CodexID
	if parent == nil || parent.registry == nil || parent.actor.Username != t.Owner || t.Owner == "" || parent.assistantID == "" || m.sys.PolicyFor == nil || !(opencode.Valid(t.Executor) || (codex && t.Job == nil)) {
		return "", errors.New("外部助手执行身份无效")
	}
	runID, cwd, text, executor, accounts, event, permission := t.ID, t.Cwd, t.Text, t.Executor, t.Accounts, t.Event, t.Ask
	actor := parent.actor
	ctx, cancel := context.WithCancel(authz.WithActor(ctx, actor.Authz()))
	parent.mu.Lock()
	if parent.externalCancel != nil {
		parent.mu.Unlock()
		cancel()
		return "", errors.New("OpenCode session busy")
	}
	defer m.sys.BrowserHub.ReleaseAgent(parent.SessionID)
	parent.externalCancel = cancel
	routine := parent.routine
	parent.mu.Unlock()
	defer func() { cancel(); parent.mu.Lock(); parent.externalCancel = nil; parent.mu.Unlock() }()
	slots := m.sys.AgentSlots
	readOnly := parent.Profile == tools.ProfileCoordinator
	if t.Job != nil {
		slots = m.sys.AgentJobSlots
		permission = nil
		if routine.RunKey != t.Job.RunKey {
			return "", errors.New("定时任务已切换")
		}
		if routine.RunKey != "" {
			readOnly = true
			text = "Use the roundpen_ prefix for every Roundpen tool. You MUST call roundpen_FinishRun exactly once when done, or roundpen_RequestRoutineConfirm to pause. Do not edit files.\n" + text
		} else {
			if cwd == "/workspace" || cwd != parent.Cwd {
				return "", errors.New("缺少项目工作目录")
			}
			switch parent.Profile {
			case tools.ProfileImplementer, tools.ProfileTester:
				permission = workerEdit
			case tools.ProfileReviewer:
				readOnly = true
			default:
				return "", errors.New("未知后台角色")
			}
			text = "Work only in the current project directory. No shell is available. Reopen edited files with the provided file tools and check the result. Report any verification you could not perform.\n" + sysagent.WorkflowGuide + "\n" + sysagent.VerificationGuide + "\n" + text
		}
	} else if routine.RunKey != "" || (parent.Profile != "" && parent.Profile != tools.ProfileCoordinator) || permission == nil {
		return "", errors.New("OpenCode 仅允许任务调度器启动后台执行")
	}
	if slots == nil {
		return "", errors.New("外部助手工作区暂时不可用")
	}
	select {
	case m.gate <- struct{}{}:
		defer func() { <-m.gate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	p := m.sys.PolicyFor(ctx, t.Owner, parent.assistantID)
	if p == nil || (p.NetworkTier != policy.NetworkAll && p.NetworkTier != policy.NetworkDevSites) {
		return "", errors.New("外部助手网络权限不可用")
	}
	if !p.Capabilities.Shell {
		if t.Job != nil && routine.RunKey == "" {
			return "", errors.New("项目后台 Agent 需要启用工作区权限")
		}
		cwd = opencode.ChatDirectory()
		readOnly = true
		text = "Use only Roundpen tools explicitly provided. No project workspace is available.\n" + text
	}
	sb, err := slots.EnsureAgent(ctx, t.Owner)
	if err != nil || sb == nil {
		return "", errors.New("外部助手工作区暂时不可用")
	}
	sandboxID := sb.ID
	var provider providers.Provider
	var model, prelude string
	var login *opencode.CodexSession
	scope := toolScope{provider: "OpenCode"}
	if codex {
		scope.provider = "Codex"
		if p.Capabilities.Shell && !readOnly {
			scope.checkout = cwd
			text = "Your current directory is temporary. Use only the Roundpen MCP tools Read, Glob, Edit and Write with absolute paths under " + cwd + " for project files. Never use apply_patch or local commands.\n" + text
		}
		login, err = accounts.PrepareCodex(ctx, m.sandboxes, sandboxID, actor.Username)
		if err != nil {
			return "", err
		}
		defer func() {
			if err := login.Close(); err != nil {
				m.log.Warn("Codex cleanup failed", "run", runID)
			}
		}()
		provider, cwd, prelude = login.Provider, login.Cwd, login.Prelude
	} else {
		provider, model, err = opencode.Prepare(ctx, m.sandboxes, sandboxID, cwd, executor, readOnly)
	}
	if err != nil {
		return "", err
	}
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
	opts := StartOpts{
		Actor: actor, Project: ProjectStart{Cwd: cwd}, expectedModel: model, stdinPrelude: prelude,
	}
	limit := freeLimitSignal{stop: func() { cancel(); child.Stop(runID) }}
	if provider.ID == opencode.ID {
		opts.stderr = &limit
	}
	ready := make(chan struct{})
	server, n := m.toolServer(parent, routine, t.Job, permission, scope, sync.OnceFunc(func() { close(ready) }))
	if n > 0 {
		opts.mcpServers = []acp.McpServer{opencode.Bridge(ctx, m.sandboxes, sandboxID, server)}
	}
	rt, err := child.Start(ctx, runID, sandboxID, provider.ID, opts)
	if err != nil {
		if codex {
			return "", errors.New("Codex 无法启动，请检查网络或重新导入 ChatGPT 登录文件")
		}
		m.log.Warn("OpenCode startup failed", "run", runID, "model", model)
		return "", errors.New("OpenCode 无法启动或未能确认所选模型，已停止")
	}
	defer child.Stop(runID)
	if codex {
		model = rt.sessionModel
		defer func() {
			if err := login.SyncLogin(); err != nil {
				m.log.Warn("Codex login sync failed", "run", runID)
			}
		}()
	}
	if n > 0 {
		select {
		case <-ready:
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(8 * time.Second):
			return "", errors.New(scope.provider + " 未连接到 Roundpen 工具，请重试")
		}
	}
	var used atomic.Int64
	rt.SetEventHandler(func(e acpclient.Event) {
		if e.Type == "usage" {
			if e.Tokens > 0 {
				used.Store(int64(e.Tokens))
			}
			if routine.TokenBudget > 0 && e.Tokens >= routine.TokenBudget {
				cancel()
			}
			return
		}
		e.Title = strings.TrimPrefix(e.Title, "roundpen_")
		event(e)
	})
	if !codex && !readOnly && permission != nil {
		rt.SetPermissionHandler(workspace.Confirm(func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			p := m.sys.PolicyFor(ctx, t.Owner, parent.assistantID)
			if ctx.Err() != nil || p == nil || !p.Capabilities.Shell || !policy.CheckDirectory(p, cwd, "readwrite").Allowed {
				return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
			}
			return permission(req)
		}))
	}
	defer rt.SetEventHandler(nil)
	defer rt.SetPermissionHandler(nil)
	event(acpclient.Event{Type: "executor_model", Text: strings.TrimPrefix(model, provider.ID+"/")})
	resp, err := rt.conn.Prompt(ctx, acp.PromptRequest{SessionId: rt.acpSID, Prompt: []acp.ContentBlock{acp.TextBlock(text)}})
	if routine.RunKey != "" && m.sys.OnRoutineTokens != nil {
		count := int(used.Load())
		if resp.Usage != nil && resp.Usage.TotalTokens > 0 {
			count = resp.Usage.TotalTokens
		}
		if count > 0 {
			m.sys.OnRoutineTokens(routine.RunKey, count)
		}
		if routine.TokenBudget > 0 && count >= routine.TokenBudget {
			return "", errors.New("已达定时任务 token 预算")
		}
	}
	if limit.hit.Load() {
		return "", opencode.ErrFreeLimit
	}
	if ctx.Err() != nil {
		_ = child.Cancel(context.WithoutCancel(ctx), runID)
		return "", ctx.Err()
	}
	if err != nil {
		if codex {
			return "", errors.New("Codex 请求失败，请检查 ChatGPT 登录、订阅额度和网络连接")
		}
		m.log.Warn("OpenCode prompt failed", "run", runID, "model", model)
		if provider.ID == opencode.GoID {
			return "", errors.New("OpenCode Go 请求失败，请检查订阅额度和工作区模型权限")
		}
		return "", errors.New("OpenCode 免费模型请求失败，可能已限流或下线，请稍后重试")
	}
	return resp.StopReason, nil
}
