package sysagent_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
)

type memHistory struct {
	rows []*agentsession.Message
}

func (m memHistory) ListModelMessages(context.Context, string, int) ([]*agentsession.Message, error) {
	return m.rows, nil
}

type captureClient struct {
	mu          sync.Mutex
	texts       []string
	toolUpdates []toolUpdate
	permCount   int
}

type toolUpdate struct {
	id     string
	status string
}

func (c *captureClient) toolStatuses() []toolUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]toolUpdate(nil), c.toolUpdates...)
}

func (c *captureClient) textsSnapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

func (c *captureClient) permissionRequests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.permCount
}

func (c *captureClient) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	c.permCount++
	c.mu.Unlock()
	allow := acp.PermissionOptionId("allow")
	return acp.RequestPermissionResponse{
		Outcome: acp.RequestPermissionOutcome{
			Selected: &acp.RequestPermissionOutcomeSelected{OptionId: allow},
		},
	}, nil
}
func (c *captureClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n.Update.AgentMessageChunk != nil && n.Update.AgentMessageChunk.Content.Text != nil {
		c.texts = append(c.texts, n.Update.AgentMessageChunk.Content.Text.Text)
	}
	if u := n.Update.ToolCallUpdate; u != nil && u.Status != nil {
		c.toolUpdates = append(c.toolUpdates, toolUpdate{
			id:     string(u.ToolCallId),
			status: string(*u.Status),
		})
	}
	return nil
}
func (c *captureClient) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, nil
}
func (c *captureClient) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, nil
}
func (c *captureClient) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal")
}
func (c *captureClient) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, nil
}
func (c *captureClient) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, nil
}
func (c *captureClient) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, nil
}
func (c *captureClient) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, nil
}

func TestAgent_ToolLoop(t *testing.T) {
	var round atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := round.Add(1)
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      "ping",
								"arguments": `{}`,
							},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "pong done"},
			}},
		})
	}))
	defer llm.Close()

	reg := tools.NewRegistry()
	reg.Register(tools.Tool{
		Name:        "ping",
		Description: "ping",
		Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		Call: func(context.Context, tools.Actor, json.RawMessage) (string, error) {
			return `{"pong":true}`, nil
		},
	})

	agent := sysagent.New(sysagent.Deps{
		LLM: sysagent.LLMConfig{
			BaseURL:    llm.URL,
			APIKey:     "k",
			Model:      "m",
			HTTPClient: llm.Client(),
		},
		Tools: reg,
		Actor: tools.Actor{Username: "u"},
	})

	// Drive over pipes like production.
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	client := &captureClient{}
	asc := acp.NewAgentSideConnection(agent, a2cW, c2aR)
	agent.SetAgentConnection(asc)
	csc := acp.NewClientSideConnection(client, c2aW, a2cR)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := csc.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber}); err != nil {
		t.Fatal(err)
	}
	sess, err := csc.NewSession(ctx, acp.NewSessionRequest{Cwd: ".", McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := csc.Prompt(ctx, acp.PromptRequest{
		SessionId: sess.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("ping please")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason == "" {
		t.Fatal("empty stop")
	}
	texts := client.textsSnapshot()
	found := false
	for _, ttxt := range texts {
		if strings.Contains(ttxt, "pong done") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected final text, got %#v", texts)
	}
	if round.Load() < 2 {
		t.Fatalf("expected 2 llm rounds, got %d", round.Load())
	}
}

func TestAgent_ReplaysPersistedHistory(t *testing.T) {
	var sawPrior atomic.Bool
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var request struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.Unmarshal(body, &request); err != nil || len(request.Messages) == 0 ||
			request.Messages[0].Role != "system" || !strings.Contains(request.Messages[0].Content, sysagent.WebMarkdownGuide) {
			t.Error("resumed conversation missing Markdown guidance in the model's system message")
		}
		if strings.Contains(string(body), "yesterday question") && strings.Contains(string(body), "try again") {
			sawPrior.Store(true)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": "ok"},
			}},
		})
	}))
	defer llm.Close()

	agent := sysagent.New(sysagent.Deps{
		LLM: sysagent.LLMConfig{
			BaseURL:    llm.URL,
			APIKey:     "k",
			Model:      "m",
			HTTPClient: llm.Client(),
		},
		SessionID: "sess-db",
		History: memHistory{rows: []*agentsession.Message{
			{Role: agentsession.RoleUser, Content: "yesterday question"},
			{Role: agentsession.RoleAssistant, Content: "yesterday answer"},
			{Role: agentsession.RoleUser, Content: "try again"},
		}},
	})
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	asc := acp.NewAgentSideConnection(agent, a2cW, c2aR)
	agent.SetAgentConnection(asc)
	csc := acp.NewClientSideConnection(&captureClient{}, c2aW, a2cR)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := csc.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber}); err != nil {
		t.Fatal(err)
	}
	sess, err := csc.NewSession(ctx, acp.NewSessionRequest{Cwd: ".", McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := csc.Prompt(ctx, acp.PromptRequest{
		SessionId: sess.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("try again")},
	}); err != nil {
		t.Fatal(err)
	}
	if !sawPrior.Load() {
		t.Fatal("expected persisted history in the LLM request")
	}
}

func TestLoopbackBase(t *testing.T) {
	if got := sysagent.LoopbackBase(":19001"); got != "http://127.0.0.1:19001" {
		t.Fatalf("got %q", got)
	}
	if got := sysagent.LoopbackBase("0.0.0.0:19001"); got != "http://127.0.0.1:19001" {
		t.Fatalf("got %q", got)
	}
	if got := sysagent.LoopbackBase("[::]:19001"); got != "http://127.0.0.1:19001" {
		t.Fatalf("got %q", got)
	}
	if got := sysagent.LoopbackBase("local:9527"); got != "http://127.0.0.1:9527" {
		t.Fatalf("got %q", got)
	}
}

func TestImagePromptReachesModelOnlyOnCurrentTurn(t *testing.T) {
	const path = "/workspace/attachments/rp-0123456789abcdef0123456789abcdef.png"
	const prompt = "Describe\n\n[Image #1] " + path
	var reads, calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Error("missing prompt", err)
			return
		}
		current := string(req.Messages[len(req.Messages)-1].Content)
		if calls.Add(1) == 1 {
			if !strings.Contains(current, "data:image/png;base64,AQID") || !strings.Contains(current, "Describe") {
				t.Errorf("missing image on wire: %s", current)
			}
		} else if strings.Contains(current, "base64") {
			t.Error("carried over image")
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer llm.Close()
	reg := tools.NewRegistry()
	reg.Register(tools.Tool{Name: "ReadImage", Call: func(_ context.Context, actor tools.Actor, raw json.RawMessage) (string, error) {
		reads.Add(1)
		if actor.Username != "u" || !strings.Contains(string(raw), path) {
			t.Error("wrong image reader or path")
		}
		return `{"_vision":{"mime":"image/png","base64":"AQID"}}`, nil
	}})
	agent := sysagent.New(sysagent.Deps{
		LLM:   sysagent.LLMConfig{BaseURL: llm.URL, APIKey: "k", Model: "m", HTTPClient: llm.Client()},
		Tools: reg, Actor: tools.Actor{Username: "u"},
		SessionID: "s", History: memHistory{rows: []*agentsession.Message{{Role: agentsession.RoleUser, Content: prompt}}},
	})
	in, send := io.Pipe()
	out, recv := io.Pipe()
	defer send.Close()
	defer recv.Close()
	client := &captureClient{}
	agent.SetAgentConnection(acp.NewAgentSideConnection(agent, recv, in))
	conn := acp.NewClientSideConnection(client, send, out)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber}); err != nil {
		t.Fatal(err)
	}
	sess, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: ".", McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{prompt, "next"} {
		if _, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: sess.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(text)}}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("reads=%d calls=%d", reads.Load(), calls.Load())
	}
}

func TestAgent_RechecksBeforeDelivery(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(map[bool]string{true: "blocked", false: "repair"}[blocked], func(t *testing.T) {
			draft := `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"提前交付"}}]}`
			script := []string{toolCallJSON("write", "Write", `{"file_path":"a.go","content":"broken"}`), draft}
			if !blocked {
				script = append(script,
					toolCallJSON("test", "Bash", `{"command":"go test ./..."}`), draft,
					toolCallJSON("repair", "Edit", `{"file_path":"a.go"}`),
					toolCallJSON("retry", "Bash", `{"command":"go test ./..."}`),
					`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已复测通过"}}]}`)
			} else {
				script = append(script, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"无法运行测试"}}]}`)
			}
			llm := llmScript(script)
			defer llm.Close()
			reg := tools.NewRegistry()
			var tests atomic.Int32
			for _, name := range []string{"Write", "Edit", "Bash"} {
				reg.Register(tools.Tool{Name: name, Mutating: true, Parameters: map[string]any{"type": "object"},
					Call: func(context.Context, tools.Actor, json.RawMessage) (string, error) {
						if name == "Bash" && tests.Add(1) == 1 {
							return `{"exitCode":1}`, nil
						}
						return `{"exitCode":0}`, nil
					}})
			}
			agent := sysagent.New(sysagent.Deps{Tools: reg, Actor: tools.Actor{Username: "u"},
				LLM: sysagent.LLMConfig{BaseURL: llm.URL, APIKey: "k", Model: "m", HTTPClient: llm.Client()}})
			client := &captureClient{}
			driveAgent(t, agent, client, "修复代码")
			got := strings.Join(client.textsSnapshot(), "")
			if strings.Contains(got, "提前交付") {
				t.Fatalf("premature text visible: %q", got)
			}
			if blocked {
				if !strings.Contains(got, "验证未完成") || !strings.Contains(got, "无法运行测试") {
					t.Fatal(got)
				}
			} else if got != "已复测通过" || tests.Load() != 2 {
				t.Fatalf("got %q after %d tests", got, tests.Load())
			}
		})
	}
}
