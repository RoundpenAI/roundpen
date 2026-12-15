package manager

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	acp "github.com/coder/acp-go-sdk"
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
	provider, model, err := opencode.Prepare(ctx, localOpenCode{}, "sandbox", dir, "opencode-go/kimi-k3")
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
	manager := New(nil, localOpenCode{}, nil, SysDeps{})
	stop, err := manager.PromptOpenCode(ctx, Actor{Username: "fixture"}, "sandbox", "run", dir,
		"Read sum.js, use the edit tool to fix the one incorrect operator in add. Preserve formatting. No shell. Reply OK.", "opencode", nil,
		func(e acpclient.Event) { t.Log(e.Type, e.Title, e.Text) },
		func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			t.Log("permission", req.ToolCall.Locations)
			for _, opt := range req.Options {
				if opt.Kind == acp.PermissionOptionKindAllowOnce && len(req.ToolCall.Locations) == 1 && req.ToolCall.Locations[0].Path == file && !approved.Swap(true) {
					return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: opt.OptionId}}}, nil
				}
			}
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
		})
	b, _ := os.ReadFile(file)
	if err != nil || stop != "end_turn" || !approved.Load() || strings.TrimSpace(string(b)) != "function add(a, b) { return a + b; }" {
		t.Fatalf("stop=%s err=%v approved=%v code=%s", stop, err, approved.Load(), b)
	}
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
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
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
