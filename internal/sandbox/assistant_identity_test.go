package sandbox_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

// Exercise the real userenv.Service without opening a database.
type identitySlots struct{}

func (identitySlots) Get(context.Context, string, string) (*userenv.Mapping, error) { return nil, nil }
func (identitySlots) List(context.Context, string) ([]userenv.Mapping, error)       { return nil, nil }
func (identitySlots) Upsert(context.Context, string, string, string, string) error  { return nil }
func (identitySlots) Delete(context.Context, string, string) error                  { return nil }

// Return one tool call, then record the tool result sent to the mock model.
type identityTransport struct{ feedback chan string }

func (r identityTransport) RoundTrip(q *http.Request) (*http.Response, error) {
	defer q.Body.Close()
	var req struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.NewDecoder(q.Body).Decode(&req); err != nil {
		return nil, err
	}
	resp := `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"r1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"pwd\"}"}}]}}]}`
	if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "tool" {
		r.feedback <- req.Messages[n-1].Content
		resp = `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(resp))}, nil
}

// The ACP manager and built-in system agent run normally. Docker exec is a stub.
func TestAssistantToolIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(userCtx("actor"), 5*time.Second)
	defer cancel()
	svc, _, _ := newTestService(t, newStubBackend("stub"))
	env := &userenv.Service{Store: identitySlots{}, Sandboxes: svc}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	feedback := make(chan string, 2)
	http.DefaultTransport = identityTransport{feedback}
	m := manager.New(nil, svc, nil, manager.SysDeps{LoopbackBase: "http://mock.invalid", AgentSlots: env})
	_, err := m.Start(ctx, "identity", "", "sysadmin", manager.StartOpts{Actor: manager.Actor{Username: "actor", Role: "user"}, AutoApprove: true})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop("identity")
	if _, err = m.Prompt(ctx, "identity", "workspace path"); err != nil {
		t.Fatal(err)
	}
	// Control case: a direct call for the same actor must also succeed.
	if _, err = env.EnsureAgent(ctx, "actor"); err != nil {
		t.Fatalf("control case with actor failed: %v", err)
	}
	select {
	case got := <-feedback:
		var result struct {
			ExitCode *int
			Stdout   string
		}
		if err := json.Unmarshal([]byte(got), &result); err != nil || result.ExitCode == nil || *result.ExitCode != 0 || result.Stdout != "ok" {
			t.Fatalf("tool result to model: %.150s", got)
		}
	default:
		t.Fatal("tool never called")
	}
}
