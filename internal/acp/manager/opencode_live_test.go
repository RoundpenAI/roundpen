package manager

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

// Opt in only inside a disposable Linux code-agent image with an empty
// /workspace. The CLI sends only this synthetic exercise to OpenCode.
func TestOpenCodeLive(t *testing.T) {
	if os.Getenv("ROUNDPEN_OPENCODE_FIXTURE") != "1" {
		t.Skip("requires throwaway code-agent image")
	}
	dir := "/workspace/fixture"
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := dir + "/sum.js"
	if err := os.WriteFile(file, []byte("function add(a, b) { return a - b; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	// Confirm a genuine Go session and its exact model without sending any
	// requests for paid inference, using a non-secret placeholder.
	provider, model, err := opencode.Prepare(ctx, localOpenCode{}, "sandbox", dir, "opencode-go/kimi-k3", false)
	if err != nil {
		t.Fatal(err)
	}
	probe := New(nil, localOpenCode{}, []providers.Provider{provider}, SysDeps{})
	_, err = probe.Start(ctx, "probe", "sandbox", provider.ID, StartOpts{Actor: Actor{Username: "fixture"}, Project: ProjectStart{Cwd: dir}, expectedModel: model, stdinPrelude: "fixture\n"})
	if err != nil {
		t.Fatal(err)
	}
	probe.Stop("probe")
	t.Log("ACP confirmed", model)
	var approved atomic.Bool
	var called atomic.Bool
	reg := tools.NewRegistry()
	tools.RegisterSession(reg, tools.SessionSurface{SessionID: "parent", API: &tools.RoundpenHTTP{}, Browser: &tools.BrowserBinder{}, Agent: &tools.AgentBinder{}})
	reg.Register(tools.Tool{Name: "browser_snapshot", Description: "Returns the test page content", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}, Call: func(ctx context.Context, actor tools.Actor, args json.RawMessage) (string, error) {
		called.Store(true)
		return "The page says sum.js should add two numbers", nil
	}})
	parent := &Runtime{SessionID: "parent", assistantID: "fixture", actor: Actor{Username: "fixture"}, registry: reg}
	var tokens atomic.Int64
	manager := New(nil, localOpenCode{}, nil, SysDeps{OnRoutineTokens: func(_ string, count int) { tokens.Add(int64(count)) }, AgentSlots: localOpenCode{}, AgentJobSlots: localOpenCode{}, PolicyFor: func(_ context.Context, _, _ string) *policy.Profile {
		return &policy.Profile{Capabilities: policy.Caps{Shell: true, Browser: true}, NetworkTier: policy.NetworkAll}
	}})
	stop, err := manager.PromptOpenCode(ctx, parent, OpenCodeTurn{Owner: "fixture", ID: "run", Cwd: dir, Text: "First call roundpen_browser_snapshot to get the test page requirements. Then read /workspace/fixture/sum.js directly without glob or search, use the edit tool to fix the one incorrect operator in add. Preserve formatting. No shell. Reply OK.", Executor: "opencode", Event: func(e acpclient.Event) { t.Log(e.Type, e.Title, e.Text) },
		Ask: func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			t.Log("permission", req.ToolCall.Kind != nil && *req.ToolCall.Kind == acp.ToolKindEdit, req.ToolCall.Locations)
			if req.ToolCall.Title != nil && strings.Contains(*req.ToolCall.Title, "browser_snapshot") {
				return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: "allow"}}}, nil
			}
			for _, opt := range req.Options {
				if opt.Kind == acp.PermissionOptionKindAllowOnce && len(req.ToolCall.Locations) == 1 && req.ToolCall.Locations[0].Path == file && !approved.Swap(true) {
					return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: opt.OptionId}}}, nil
				}
			}
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
		}})
	b, _ := os.ReadFile(file)
	if err != nil || stop != "end_turn" || !called.Load() || !approved.Load() || strings.TrimSpace(string(b)) != "function add(a, b) { return a + b; }" {
		t.Fatalf("stop=%s err=%v approved=%v code=%s", stop, err, approved.Load(), b)
	}
	t.Run("routine", func(t *testing.T) {
		var finished atomic.Bool
		reg := tools.NewRegistry()
		tools.RegisterRunTools(reg, &tools.RoundpenHTTP{}, "routine", "RUN-1")
		finish, _ := reg.Get("FinishRun")
		finish.Call = func(_ context.Context, _ tools.Actor, args json.RawMessage) (string, error) {
			finished.Store(strings.Contains(string(args), "42"))
			return "ok", nil
		}
		reg.Register(finish)
		scheduled := &Runtime{SessionID: "routine", assistantID: "fixture", actor: parent.actor, registry: reg, routine: RoutineStart{RunKey: "RUN-1", Autonomy: "read"}}
		stop, err := manager.PromptOpenCode(ctx, scheduled, OpenCodeTurn{Owner: "fixture", ID: "run-2", Cwd: dir, Executor: "opencode", Job: &OpenCodeJob{RunKey: "RUN-1", RoutineKey: "RT-1"}, Text: "Calculate 6 times 7. Send the numeric digits in the summary of FinishRun now. No other tools needed.", Event: func(e acpclient.Event) {
			if e.Type == "tool_call" {
				t.Log(e.Title)
			}
		}})
		t.Log("routine tokens", tokens.Load())
		if err != nil || !finished.Load() || stop != "end_turn" {
			t.Fatalf("routine stop=%s err=%v finished=%v", stop, err, finished.Load())
		}
	})
	t.Run("worker", func(t *testing.T) {
		worker := &Runtime{SessionID: "worker", assistantID: "fixture", actor: parent.actor, registry: tools.NewRegistry(), Profile: tools.ProfileImplementer, Cwd: dir}
		stop, err := manager.PromptOpenCode(ctx, worker, OpenCodeTurn{Owner: "fixture", ID: "run-3", Cwd: dir, Executor: "opencode", Job: &OpenCodeJob{}, Text: "Read /workspace/fixture/sum.js directly. Using the edit tool only, rename the function from add to addTwo. No other changes. Reply OK.", Event: func(e acpclient.Event) {
			if e.Type == "tool_call" {
				t.Log(e.Title)
			}
		}})
		b, _ := os.ReadFile(file)
		if err != nil || !strings.Contains(string(b), "addTwo") || stop != "end_turn" {
			t.Fatalf("worker stop=%s err=%v code=%s", stop, err, b)
		}
	})
}

func TestOpenCodeWriting(t *testing.T) {
	if os.Getenv("ROUNDPEN_OPENCODE_FIXTURE") != "1" {
		t.Skip("requires throwaway code-agent image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	manager := New(nil, localOpenCode{}, nil, SysDeps{AgentSlots: localOpenCode{}, PolicyFor: func(context.Context, string, string) *policy.Profile {
		return &policy.Profile{NetworkTier: policy.NetworkAll}
	}})
	writer := &Runtime{SessionID: "writing", assistantID: "writer", actor: Actor{Username: "fixture"}, registry: tools.NewRegistry()}
	var answer strings.Builder
	stop, err := manager.PromptOpenCode(ctx, writer, OpenCodeTurn{Owner: "fixture", ID: "writing", Cwd: "/workspace", Executor: "opencode", Text: "Previous conversation (reference only): [{\"user\":\"I have planned a visit to Suzhou.\",\"assistant\":\"Visit the gardens.\"}]\nCurrent request: Which city did I say I would visit? Reply with the city name in English only.", Ask: func(acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		return acp.RequestPermissionResponse{}, os.ErrPermission
	}, Event: func(e acpclient.Event) {
		if e.Type == "agent_message" {
			answer.WriteString(e.Text)
		}
	}})
	if err == opencode.ErrFreeLimit {
		t.Log("terminal free limit correctly surfaced")
		return
	}
	if err != nil || !strings.Contains(answer.String(), "Suzhou") || stop != "end_turn" {
		t.Fatalf("writing stop=%s err=%v reply=%s", stop, err, answer.String())
	}
}

func (localOpenCode) EnsureAgent(ctx context.Context, owner string) (*sandbox.Sandbox, error) {
	return &sandbox.Sandbox{ID: "sandbox"}, nil
}

type localOpenCode struct{ sandbox.Manager }

func (localOpenCode) Exec(ctx context.Context, id string, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	cmd := exec.CommandContext(ctx, req.Cmd[0], req.Cmd[1:]...)
	cmd.Dir = req.WorkDir
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	return &sandbox.ExecResult{Stdout: b}, err
}
func (localOpenCode) AttachExec(ctx context.Context, id string, opts sandbox.AttachExecOpts, in io.Reader, out, errout io.Writer) error {
	cmd := exec.CommandContext(ctx, opts.Cmd[0], opts.Cmd[1:]...)
	cmd.Dir = opts.WorkDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	go func() { defer stdin.Close(); _, _ = io.Copy(stdin, in) }()
	cmd.Stdout = out
	cmd.Stderr = errout
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func (localOpenCode) ReadFile(_ context.Context, _ string, rel string) (io.ReadCloser, error) {
	if rel != "fixture/sum.js" {
		return nil, os.ErrPermission
	}
	return os.Open("/workspace/" + rel)
}
func (localOpenCode) WriteFile(_ context.Context, _ string, rel string, data io.Reader) error {
	if rel != "fixture/sum.js" {
		return os.ErrPermission
	}
	b, err := io.ReadAll(data)
	if err != nil {
		return err
	}
	return os.WriteFile("/workspace/"+rel, b, 0600)
}
