package manager

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type sampleNAS struct {
	tools.HostFiles
	reads atomic.Int32
}

func (s *sampleNAS) OpenHost(_ context.Context, a tools.Actor, file string) (io.ReadCloser, os.FileInfo, error) {
	if a.Username != "alice" || file != "/vol1/granted/test.txt" {
		return nil, nil, os.ErrPermission
	}
	s.reads.Add(1)
	return io.NopCloser(strings.NewReader("synthetic text")), nil, nil
}

func connectToolServer(t *testing.T, m *Manager, rt *Runtime, job *OpenCodeJob, ask opencode.Ask) *mcp.ClientSession {
	t.Helper()
	server, _ := m.toolServer(rt, rt.routine, job, ask, toolScope{provider: "OpenCode"}, func() {})
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	c := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	cc, err := c.Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return cc
}

func TestOpenCodeToolApprovalAndGrants(t *testing.T) {
	host := &sampleNAS{}
	reg := tools.NewRegistry()
	tools.RegisterSession(reg, tools.SessionSurface{Agent: &tools.AgentBinder{Host: host}, Browser: &tools.BrowserBinder{}})
	rt := &Runtime{SessionID: "test", assistantID: "assistant", actor: Actor{Username: "alice"}, registry: reg}
	var approved, revoked atomic.Bool
	m := New(nil, nil, nil, SysDeps{PolicyFor: func(_ context.Context, owner, assistant string) *policy.Profile {
		if owner != "alice" || assistant != "assistant" || revoked.Load() {
			return nil
		}
		return &policy.Profile{Capabilities: policy.Caps{Shell: true}, NetworkTier: policy.NetworkAll, DirectoryGrants: []policy.DirGrant{{Path: "/vol1/granted", Mode: "read"}}}
	}})
	cc := connectToolServer(t, m, rt, nil, func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		if !approved.Load() {
			return acp.RequestPermissionResponse{}, nil
		}
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: "allow"}}}, nil
	})
	call := func(name string, args map[string]string) bool {
		res, err := cc.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		return err == nil && !res.IsError
	}
	args := map[string]string{"file_path": "/vol1/granted/test.txt"}
	if call("Read", args) || host.reads.Load() != 0 {
		t.Fatal("unapproved read")
	}
	approved.Store(true)
	if !call("Read", args) || host.reads.Load() != 1 {
		t.Fatal("approved NAS read failed")
	}
	if call("Read", map[string]string{"file_path": "/workspace/other"}) || call("Read", map[string]string{"file_path": "/vol1/other"}) || call("Bash", nil) || call("HostDelete", nil) || call("browser_snapshot", nil) {
		t.Fatal("scope exceeded")
	}
	revoked.Store(true)
	if call("Read", args) || host.reads.Load() != 1 {
		t.Fatal("revocation ignored")
	}
}

func TestOpenCodeScheduledTools(t *testing.T) {
	job := &OpenCodeJob{RunKey: "run-1", RoutineKey: "routine-1", Hosts: []string{"example.org"}}
	rt := &Runtime{SessionID: "test", assistantID: "assistant", actor: Actor{Username: "alice"}, registry: tools.NewRegistry(), routine: RoutineStart{RunKey: job.RunKey, Autonomy: "browse"}}
	var calls atomic.Int32
	for _, name := range []string{"browser_snapshot", "browser_navigate", "UpdateRoutineState", "FinishRun"} {
		rt.registry.Register(tools.Tool{Name: name, Parameters: map[string]any{"type": "object"}, Call: func(context.Context, Actor, json.RawMessage) (string, error) {
			calls.Add(1)
			if name == "browser_snapshot" {
				return `{"url":"https://elsewhere.example/","text":"private"}`, nil
			}
			return `{"url":"https://example.org/"}`, nil
		}})
	}
	m := New(nil, nil, nil, SysDeps{PolicyFor: func(context.Context, string, string) *policy.Profile {
		return &policy.Profile{Capabilities: policy.Caps{Shell: true, Browser: true}, NetworkTier: policy.NetworkAll}
	}})
	cc := connectToolServer(t, m, rt, job, nil)
	call := func(name, key, value string) bool {
		res, err := cc.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]string{key: value}})
		return err == nil && !res.IsError
	}
	if call("browser_navigate", "url", "https://example.org.evil.example/") || call("UpdateRoutineState", "key", "routine-2") || calls.Load() != 0 {
		t.Fatal("unexpected job access")
	}
	if !call("browser_navigate", "url", "https://example.org/") || call("browser_snapshot", "", "") {
		t.Fatal("unexpected browser scope")
	}
	if !call("UpdateRoutineState", "key", "routine-1") || !call("FinishRun", "summary", "done") || call("FinishRun", "summary", "again") {
		t.Fatal("job completion should be bound and single use")
	}
	for _, name := range []string{"browser_navigate", "browser_snapshot", "browser_click", "HostMkdir", "Write", "Bash", "CreateRoutine", "DelegateProjectWork"} {
		if openCodeTool(name, "", RoutineStart{RunKey: "x", Autonomy: "read"}) || openCodeTool(name, tools.ProfileReviewer, RoutineStart{}) {
			t.Fatal("forbidden read-only tool", name)
		}
	}
}

// A terminal free refusal is reported out of band by the CLI wrapper.
// Keep the ACP pipe open to simulate a CLI sleeping between retries.
type refusedCLI struct{ localOpenCode }

func (refusedCLI) Exec(context.Context, string, sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	return &sandbox.ExecResult{Stdout: []byte("opencode/deepseek-v4.1-flash-free\n" + `{"id":"deepseek-v4.1-flash-free","providerID":"opencode","status":"active","api":{"id":"deepseek-v4.1-flash-free","url":"https://opencode.ai/inference/v1"},"capabilities":{"toolcall":true},"cost":{"input":0,"output":0}}`)}, nil
}
func (refusedCLI) AttachExec(ctx context.Context, id string, opts sandbox.AttachExecOpts, in io.Reader, out, errout io.Writer) error {
	dec := json.NewDecoder(in)
	for {
		var req struct {
			ID     any
			Method string
		}
		if err := dec.Decode(&req); err != nil {
			return err
		}
		var result json.RawMessage
		switch req.Method {
		case "initialize":
			result = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{}}`)
		case "session/new":
			result = json.RawMessage(`{"sessionId":"writing","configOptions":[{"id":"model","name":"Model","type":"select","currentValue":"opencode/deepseek-v4.1-flash-free","options":[]}]}`)
		case "session/prompt":
			io.WriteString(errout, "ROUNDPEN_OPENCODE_FREE_LIMIT\n")
			<-ctx.Done()
			return ctx.Err()
		default:
			continue
		}
		if err := json.NewEncoder(out).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			return err
		}
	}
}

func TestOpenCodeTerminalLimitClosesSleepingCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	m := New(nil, refusedCLI{}, nil, SysDeps{AgentSlots: localOpenCode{}, PolicyFor: func(context.Context, string, string) *policy.Profile {
		return &policy.Profile{NetworkTier: policy.NetworkDevSites}
	}})
	parent := &Runtime{SessionID: "chat", registry: tools.NewRegistry(), actor: Actor{Username: "alice"}, assistantID: "writer"}
	_, err := m.PromptOpenCode(ctx, parent, OpenCodeTurn{Owner: "alice", ID: "new", Cwd: "/workspace", Executor: "opencode", Text: "fixture", Ask: func(acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		return acp.RequestPermissionResponse{}, os.ErrPermission
	}, Event: func(acpclient.Event) {}})
	if err != opencode.ErrFreeLimit || ctx.Err() != nil || parent.stopExternal() {
		t.Fatal("terminal refusal did not close the turn", err)
	}
}

func TestCodexCheckoutScope(t *testing.T) {
	scope := toolScope{provider: "Codex", checkout: "/workspace/repo"}
	for _, file := range []string{"/workspace/repo2/test", "/workspace/repo/../file", "/workspace/repo/.git/config", "/workspace/repo/.roundpen/log", "/tmp/auth.json"} {
		if scope.contains(file) {
			t.Fatal(file)
		}
	}
	if !scope.contains("/workspace/repo/main.go") || (toolScope{}).contains("/workspace/repo/main.go") {
		t.Fatal("checkout not confined")
	}
}
