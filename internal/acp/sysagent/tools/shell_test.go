package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type stubAgentSlots struct {
	id    string
	user  string
	calls int
	fail  error
}

func (s *stubAgentSlots) EnsureAgent(_ context.Context, userID string) (*sandbox.Sandbox, error) {
	s.calls++
	s.user = userID
	if s.fail != nil {
		return nil, s.fail
	}
	return &sandbox.Sandbox{ID: s.id, Name: "agent-alice", Status: sandbox.StatusRunning}, nil
}

type stubExec struct {
	id         string
	cmd        []string
	workdir    string
	env        map[string]string
	launchEnv  map[string]string
	ws         string
	res        *sandbox.ExecResult
	queue      []*sandbox.ExecResult
	fail       error
	hold       bool
	launchFail *sandbox.ExecResult
}

func stubScript(req sandbox.ExecRequest) string {
	if len(req.Cmd) >= 3 {
		return req.Cmd[2]
	}
	return ""
}

func stubLaunch(script string) bool {
	return strings.Contains(script, "roundpen-jobs") && strings.Contains(script, "setsid")
}

func stubStatus(script string) bool {
	return strings.Contains(script, "OFFSET") && strings.Contains(script, "STATUS")
}

func stubExited(res *sandbox.ExecResult) *sandbox.ExecResult {
	exit := 0
	out := "ok\n"
	if res != nil {
		exit = res.ExitCode
		out = string(res.Stdout) + string(res.Stderr)
		if out == "" {
			out = ""
		}
	}
	payload := fmt.Sprintf("STATUS exited\nEXIT %d\nSIZE %d\nOFFSET 0\n---\n%s", exit, len(out), out)
	return &sandbox.ExecResult{ExitCode: 0, Stdout: []byte(payload)}
}

func (s *stubExec) Exec(_ context.Context, id string, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	s.id = id
	s.cmd = append([]string(nil), req.Cmd...)
	s.workdir = req.WorkDir
	s.env = req.Env
	if stubLaunch(stubScript(req)) {
		s.launchEnv = req.Env
	}
	if s.fail != nil {
		return nil, s.fail
	}
	if len(s.queue) > 0 {
		r := s.queue[0]
		s.queue = s.queue[1:]
		return r, nil
	}
	script := stubScript(req)
	if stubLaunch(script) {
		if s.launchFail != nil {
			return s.launchFail, nil
		}
		return &sandbox.ExecResult{ExitCode: 0}, nil
	}
	if stubStatus(script) {
		if s.res != nil && strings.HasPrefix(string(s.res.Stdout), "STATUS") {
			return s.res, nil
		}
		if s.hold {
			return &sandbox.ExecResult{ExitCode: 0, Stdout: []byte("STATUS running\nEXIT -\nSIZE 0\nOFFSET 0\n---\n")}, nil
		}
		return stubExited(s.res), nil
	}
	if s.res != nil {
		return s.res, nil
	}
	return &sandbox.ExecResult{ExitCode: 0, Stdout: []byte("ok\n")}, nil
}

func (s *stubExec) WorkspaceHostPath(_ context.Context, _ string) (string, error) {
	return s.ws, nil
}

func TestBashUsesAgentSlot(t *testing.T) {
	slots := &stubAgentSlots{id: "sb-agent"}
	ex := &stubExec{ws: t.TempDir()}
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{Slots: slots, Exec: ex})

	out, err := reg.Call(context.Background(), tools.Actor{Username: "alice"}, "Bash", json.RawMessage(`{"command":"git --version"}`))
	if err != nil {
		t.Fatal(err)
	}
	if slots.user != "alice" || slots.calls < 1 {
		t.Fatalf("slots user=%q calls=%d", slots.user, slots.calls)
	}
	if ex.id != "sb-agent" {
		t.Fatalf("exec id=%q", ex.id)
	}
	if ex.launchEnv["ROUNDPEN_BG_CMD"] != "git --version" || ex.launchEnv["ROUNDPEN_BG_WORKDIR"] != "/workspace" {
		t.Fatalf("env cmd=%q workdir=%q", ex.launchEnv["ROUNDPEN_BG_CMD"], ex.launchEnv["ROUNDPEN_BG_WORKDIR"])
	}
	if !strings.Contains(out, `"exitCode":0`) || !strings.Contains(out, "ok") {
		t.Fatalf("out=%s", out)
	}
}

func TestBashRequiresCommand(t *testing.T) {
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{
		Slots: &stubAgentSlots{id: "sb"},
		Exec:  &stubExec{ws: t.TempDir()},
	})
	if _, err := reg.Call(context.Background(), tools.Actor{Username: "alice"}, "Bash", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error")
	}
}

func TestBashNonZeroExit(t *testing.T) {
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{
		Slots: &stubAgentSlots{id: "sb"},
		Exec: &stubExec{
			ws:  t.TempDir(),
			res: &sandbox.ExecResult{ExitCode: 128, Stderr: []byte("fatal: not a git repo\n")},
		},
	})
	out, err := reg.Call(context.Background(), tools.Actor{Username: "alice"}, "Bash", json.RawMessage(`{"command":"git status"}`))
	if err == nil {
		t.Fatal("expected exit error")
	}
	if !strings.Contains(out, `"exitCode":128`) || !strings.Contains(out, "not a git repo") {
		t.Fatalf("out=%s err=%v", out, err)
	}
}

func TestBashYieldsWhenStillRunning(t *testing.T) {
	ex := &stubExec{ws: t.TempDir(), hold: true}
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{Slots: &stubAgentSlots{id: "sb"}, Exec: ex})
	out, err := reg.Call(context.Background(), tools.Actor{Username: "alice"}, "Bash", json.RawMessage(`{"command":"sleep 30","timeout":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"status":"running"`) || !strings.Contains(out, `"id":`) {
		t.Fatalf("out=%s", out)
	}
}

func TestBashYieldsOnSteer(t *testing.T) {
	ex := &stubExec{ws: t.TempDir(), hold: true}
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{Slots: &stubAgentSlots{id: "sb"}, Exec: ex})
	watch := tools.NewSteerWatch()
	ctx := tools.WithSteerWatch(context.Background(), watch)
	done := make(chan string, 1)
	go func() {
		out, err := reg.Call(ctx, tools.Actor{Username: "alice"}, "Bash", json.RawMessage(`{"command":"sleep 30","timeout":30}`))
		if err != nil {
			done <- err.Error()
			return
		}
		done <- out
	}()
	time.Sleep(50 * time.Millisecond)
	watch.Notify()
	select {
	case out := <-done:
		if !strings.Contains(out, `"status":"running"`) {
			t.Fatalf("out=%s", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Bash did not yield after steer")
	}
}

func TestBashDescriptionHasNoSandbox(t *testing.T) {
	reg := tools.NewRegistry()
	tools.RegisterShell(reg, &tools.AgentBinder{
		Slots: &stubAgentSlots{id: "sb"},
		Exec:  &stubExec{ws: t.TempDir()},
	})
	for _, tool := range reg.List() {
		if strings.Contains(strings.ToLower(tool.Name), "sandbox") {
			t.Fatalf("name %q", tool.Name)
		}
		if strings.Contains(strings.ToLower(tool.Description), "sandbox") {
			t.Fatalf("desc %q", tool.Description)
		}
		if tool.Name == "roundpen_ensure_agent" {
			t.Fatal("ensure tool must not be registered")
		}
	}
}
