package manager_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/automode"
	"github.com/RoundpenAI/roundpen/internal/devenv"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/search"
	"github.com/RoundpenAI/roundpen/internal/workspace"
)

type noopMgr struct{}

func (noopMgr) Create(context.Context, sandbox.CreateRequest) (*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Get(context.Context, string) (*sandbox.Sandbox, error) { return nil, nil }
func (noopMgr) List(context.Context, sandbox.ListFilter) ([]*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Resolve(context.Context, sandbox.ResolveRequest) (*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Stop(context.Context, string) error   { return nil }
func (noopMgr) Delete(context.Context, string) error { return nil }
func (noopMgr) SetTimeout(context.Context, string, time.Duration) (*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Connect(context.Context, string) (*sandbox.Sandbox, bool, error) {
	return nil, false, nil
}
func (noopMgr) Refresh(context.Context, string) (*sandbox.Sandbox, error) { return nil, nil }
func (noopMgr) Rename(context.Context, string, string) (*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Update(context.Context, string, sandbox.UpdateRequest) (*sandbox.Sandbox, error) {
	return nil, nil
}
func (noopMgr) Exec(context.Context, string, sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	return nil, nil
}
func (noopMgr) RefreshTemplateImage(context.Context, string) (string, bool, string, error) {
	return "", false, "", nil
}
func (noopMgr) RefreshImage(context.Context, string) (string, bool, string, error) {
	return "", false, "", nil
}
func (noopMgr) ListFiles(context.Context, string, string) ([]workspace.DirEntry, error) {
	return nil, nil
}
func (noopMgr) StatFile(context.Context, string, string) (*workspace.FileStat, error) {
	return nil, nil
}
func (noopMgr) ReadFile(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(nil), nil
}
func (noopMgr) WriteFile(context.Context, string, string, io.Reader) error { return nil }
func (noopMgr) RemoveFile(context.Context, string, string) error           { return nil }
func (noopMgr) WorkspaceHostPath(context.Context, string) (string, error) {
	return "", nil
}
func (noopMgr) Dial(context.Context, string, int) (net.Conn, error) { return nil, nil }
func (noopMgr) Touch(context.Context, string) error                 { return nil }
func (noopMgr) AttachTerminal(context.Context, string, string, sandbox.TerminalOpts, io.Reader, io.Writer) error {
	return nil
}
func (noopMgr) ResizeTerminal(context.Context, string, string, uint16, uint16) error {
	return nil
}
func (noopMgr) AttachExec(context.Context, string, sandbox.AttachExecOpts, io.Reader, io.Writer, io.Writer) error {
	return nil
}

var _ sandbox.Manager = noopMgr{}

type runWorkspace struct {
	noopMgr
	execs chan sandbox.ExecRequest
}

func (w runWorkspace) EnsureAgent(context.Context, string) (*sandbox.Sandbox, error) {
	return &sandbox.Sandbox{ID: "agent"}, nil
}

func (w runWorkspace) Exec(_ context.Context, _ string, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	w.execs <- req
	script := ""
	if len(req.Cmd) >= 3 {
		script = req.Cmd[2]
	}
	if strings.Contains(script, "OFFSET") {
		return &sandbox.ExecResult{Stdout: []byte("STATUS exited\nEXIT 0\nSIZE 0\nOFFSET 0\n---\n")}, nil
	}
	return &sandbox.ExecResult{}, nil
}

// Exercise the actual ACP pipe, tool approval and both Bash launch paths on a
// reused session. Repository selection must not persist on the session binder.
func TestGitRunShellDirectory(t *testing.T) {
	cases := []struct {
		repo, workdir string
		background    bool
		want          string
	}{
		{"repos/team/my app", "", false, "/workspace/repos/team/my app"},
		{"repos/team/my app", "", true, "/workspace/repos/team/my app"},
		{"other", "web", false, "/workspace/other/web"},
		{"other", "./web", true, "/workspace/other/web"},
		{"other", "/workspace/override", false, "/workspace/override"},
		{"other", "/workspace/override", true, "/workspace/override"},
		{".", "", false, "/workspace"},
		{"", "", false, "/workspace/session"},
	}
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1)) - 1
		if n%2 == 1 {
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
			return
		}
		tc := cases[n/2]
		input := map[string]any{"command": "node --version", "run_in_background": tc.background}
		if tc.workdir != "" {
			input["workdir"] = tc.workdir
		}
		args, _ := json.Marshal(input)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "tool_calls", "message": map[string]any{
				"role": "assistant", "tool_calls": []any{map[string]any{
					"id": "call", "type": "function", "function": map[string]string{"name": "Bash", "arguments": string(args)},
				}},
			},
		}}})
	}))
	defer llm.Close()
	ws := runWorkspace{execs: make(chan sandbox.ExecRequest, 8)}
	m := manager.New(nil, ws, nil, manager.SysDeps{
		AgentSlots: ws,
		LLM: func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: llm.URL, APIKey: "test", Model: "test"}
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	rt, err := m.Start(ctx, "session", "", "sysadmin", manager.StartOpts{
		Actor: manager.Actor{Username: "alice"}, Project: manager.ProjectStart{Cwd: "/workspace/session"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("session")
	rt.SetPermMode(automode.ModeAll)
	for _, tc := range cases {
		if _, err := m.PromptInRepository(ctx, "session", "check node", tc.repo); err != nil {
			t.Fatal(err)
		}
		select {
		case req := <-ws.execs:
			dir, cmd := req.Env["ROUNDPEN_BG_WORKDIR"], req.Env["ROUNDPEN_BG_CMD"]
			if dir != tc.want || !strings.HasPrefix(cmd, devenv.ShellPrefix) || !strings.HasSuffix(cmd, "node --version") {
				t.Fatalf("%+v: dir=%q cmd=%q", tc, dir, cmd)
			}
			if !tc.background {
				select {
				case <-ws.execs:
				case <-time.After(2 * time.Second):
					t.Fatalf("%+v: Bash did not poll the job", tc)
				}
			}
		default:
			t.Fatalf("%+v: Bash was not executed", tc)
		}
	}
	if _, err := m.PromptInRepository(ctx, "session", "check node", "../outside"); err == nil {
		t.Fatal("accepted a repository outside the workspace")
	}
}

func TestManager_SysadminPromptNoSandbox(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/llmgw/openai/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "hello from sysagent"}, "finish_reason": "stop"},
			},
		})
	}))
	defer llm.Close()

	m := manager.New(slog.Default(), noopMgr{}, providers.Default(), manager.SysDeps{
		LoopbackBase: llm.URL,
		LLMKey:       "vk-test",
		LLM: func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: llm.URL + "/llmgw/openai", APIKey: "vk-test", Model: "gpt-test"}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rt, err := m.Start(ctx, "sess-1", "", "sysadmin", manager.StartOpts{
		Actor: manager.Actor{Username: "u", Role: "user", APIKey: "k"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer m.Stop("sess-1")

	var saw atomic.Bool
	rt.SetEventHandler(func(ev acpclient.Event) {
		if ev.Type == "agent_message" && ev.Text != "" {
			saw.Store(true)
		}
	})

	stop, err := m.Prompt(ctx, "sess-1", "hi")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if stop == "" {
		t.Fatal("empty stop reason")
	}
	if !saw.Load() {
		t.Fatal("expected agent_message event")
	}
}

func TestProviders_NeedsSandbox(t *testing.T) {
	sys, ok := providers.ByID(providers.Default(), "sysadmin")
	if !ok || providers.NeedsSandbox(sys) {
		t.Fatalf("sysadmin should not need sandbox: %+v", sys)
	}
	stdio, ok := providers.ByID(providers.Default(), "stdio")
	if !ok || !providers.NeedsSandbox(stdio) {
		t.Fatalf("stdio should need sandbox: %+v", stdio)
	}
	claude, ok := providers.ByID(providers.Default(), "claude")
	if !ok || !providers.NeedsSandbox(claude) || claude.TemplateID != "code-agent" || claude.Command != "claude-agent-acp" {
		t.Fatalf("claude provider: %+v", claude)
	}
	codex, ok := providers.ByID(providers.Default(), "codex")
	if !ok || !providers.NeedsSandbox(codex) || codex.TemplateID != "code-agent" || codex.Command != "codex-acp" {
		t.Fatalf("codex provider: %+v", codex)
	}
}

func TestStartReadsWebSearchGetter(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer llm.Close()

	var calls atomic.Int32
	m := manager.New(slog.Default(), noopMgr{}, providers.Default(), manager.SysDeps{
		LoopbackBase: llm.URL,
		LLMKey:       "vk-test",
		LLM: func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: llm.URL + "/llmgw/openai", APIKey: "vk-test", Model: "gpt-test"}
		},
		WebSearch: func(userID string) search.Config {
			calls.Add(1)
			if userID != "u" {
				t.Errorf("resolver must receive the session user, got %q", userID)
			}
			return search.Config{Endpoint: "https://api.tavily.com", APIKey: "tvly-test"}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if _, err := m.Start(ctx, "sess-web", "", "sysadmin", manager.StartOpts{
		Actor: manager.Actor{Username: "u", Role: "user", APIKey: "k"},
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer m.Stop("sess-web")

	if calls.Load() == 0 {
		t.Fatal("WebSearch resolver must be read when a runtime starts")
	}
}

func TestSystemOpenCodeIsScopedToOneRun(t *testing.T) {
	const selection = "opencode-system/opencode-go/office/glm-5.4"
	var count atomic.Int32
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		buf, _ := io.ReadAll(r.Body)
		var req struct{ Model string }
		if err := json.Unmarshal(buf, &req); err != nil {
			t.Error(err)
		}
		if n == 1 {
			if r.URL.Path != "/llmgw/office/v1/chat/completions" || req.Model != "glm-5.4" || strings.Contains(string(buf), "profile-private") || strings.Contains(string(buf), selection) {
				t.Error("incorrect system service route or unrequested history")
			}
		} else if r.URL.Path != "/llmgw/default/v1/chat/completions" || req.Model != "default" || !strings.Contains(string(buf), "profile-private") {
			t.Error("explicit selection leaked into the next turn")
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer relay.Close()
	m := manager.New(slog.Default(), noopMgr{}, providers.Default(), manager.SysDeps{
		LLM: func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: relay.URL + "/llmgw/default", Model: "default", APIKey: "fixture"}
		},
		OpenCodeLLM: func(owner, executor string) (sysagent.LLMConfig, error) {
			if owner != "me" || executor != selection {
				return sysagent.LLMConfig{}, sysagent.ErrLLMNotConfigured
			}
			return sysagent.LLMConfig{BaseURL: relay.URL + "/llmgw/office", Model: "glm-5.4", APIKey: "fixture"}, nil
		},
		UserContext: func(context.Context, string) string { return "profile-private" },
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := m.Start(ctx, "chat", "", "sysadmin", manager.StartOpts{Actor: manager.Actor{Username: "me", Role: "user"}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("chat")
	if _, err := m.PromptRun(ctx, "chat", "hello", "", selection); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PromptRun(ctx, "chat", "reject stale", "", "stale"); err == nil {
		t.Fatal("unexpected fallback")
	}
	if _, err := m.Prompt(ctx, "chat", "next"); err != nil {
		t.Fatal(err)
	}
	if count.Load() != 2 {
		t.Fatal(count.Load())
	}
}
