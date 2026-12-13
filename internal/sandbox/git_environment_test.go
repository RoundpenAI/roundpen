package sandbox_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/backend"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
)

type gitBackend struct {
	*stubBackend
	execEnv     map[string]string
	terminalEnv []string
}

func (b *gitBackend) Exec(ctx context.Context, id string, opts backend.ExecOpts) (*backend.ExecResult, error) {
	b.execEnv = opts.Env
	return b.stubBackend.Exec(ctx, id, opts)
}

func (b *gitBackend) AttachPTY(_ context.Context, _, _ string, opts backend.PTYOpts, _ io.Reader, _ io.Writer) error {
	b.terminalEnv = opts.Env
	return b.execErr
}

func TestGitGrantsOnlyForOwnerAndInvocation(t *testing.T) {
	ctx := userCtx("alice")
	be := &gitBackend{stubBackend: newStubBackend("stub")}
	grants, revoked := 0, 0
	grant := func(_ context.Context, owner string, terminal bool) (map[string]string, func(), error) {
		if owner != "alice" {
			t.Fatalf("grant for unexpected owner %q", owner)
		}
		grants++
		val := "exec"
		if terminal {
			val = "terminal"
		}
		return map[string]string{"GRANT": val}, func() { revoked++ }, nil
	}
	svc := sandbox.NewService(newMemStore(), be, local.New(t.TempDir()), "host", time.Minute, nil, sandbox.WithGitEnvironment(grant))
	sb, err := svc.Create(ctx, sandbox.CreateRequest{AccountWorkspace: true, Metadata: map[string]string{"slot": "agent"}})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"KEEP": "yes"}
	be.execErr = errors.New("backend failed")
	if _, err := svc.Exec(ctx, sb.ID, sandbox.ExecRequest{Env: env}); !errors.Is(err, be.execErr) {
		t.Fatal(err)
	}
	if grants != 1 || revoked != 1 || be.execEnv["GRANT"] != "exec" || be.execEnv["KEEP"] != "yes" || len(env) != 1 {
		t.Fatalf("exec env %v, original %v, grants=%d revoked=%d", be.execEnv, env, grants, revoked)
	}
	opts := sandbox.TerminalOpts{Env: []string{"TERM=xterm"}}
	if err := svc.AttachTerminal(ctx, sb.ID, "term", opts, nil, nil); !errors.Is(err, be.execErr) {
		t.Fatal(err)
	}
	if grants != 2 || revoked != 2 || !slices.Equal(be.terminalEnv, []string{"TERM=xterm", "GRANT=terminal"}) {
		t.Fatalf("PTY env %v, grants=%d revoked=%d", be.terminalEnv, grants, revoked)
	}
	if err := svc.AttachTerminal(adminCtx(), sb.ID, "admin", opts, nil, nil); !errors.Is(err, be.execErr) {
		t.Fatal(err)
	}
	if grants != 2 || !slices.Equal(be.terminalEnv, opts.Env) {
		t.Fatal("admin received another account's credentials")
	}
	other, err := svc.Create(ctx, sandbox.CreateRequest{Name: "other", Metadata: map[string]string{"slot": "agent"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Exec(ctx, other.ID, sandbox.ExecRequest{}); !errors.Is(err, be.execErr) {
		t.Fatal(err)
	}
	if grants != 2 || be.execEnv["GRANT"] != "" {
		t.Fatal("received Git grant outside of account workspace")
	}
}
