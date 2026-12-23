package rungit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type testWorkspace struct {
	dir string
	t   *testing.T
}

func (w testWorkspace) EnsureAgent(ctx context.Context, owner string) (*sandbox.Sandbox, error) {
	a, ok := authz.From(ctx)
	if !ok || a.Username != "user" || owner != "user" || a.Admin {
		return nil, errors.New("wrong owner")
	}
	return &sandbox.Sandbox{ID: "test"}, nil
}
func (w testWorkspace) Exec(ctx context.Context, id string, r sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	p := policy.FromContext(ctx)
	if id != "test" || r.WorkDir != "/workspace" || p == nil || p.NetworkTier != policy.NetworkNone || p.GitProxy != nil {
		w.t.Fatal("wrong sandbox")
	}
	cmd := exec.CommandContext(ctx, r.Cmd[0], r.Cmd[1:]...)
	cmd.Dir = w.dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		w.t.Log(stderr.String(), err)
		return nil, err
	}
	return &sandbox.ExecResult{Stdout: out}, nil
}

func TestSnapshotAndCommit(t *testing.T) {
	ctx := t.Context()
	w := testWorkspace{t.TempDir(), t}
	dir := filepath.Join(w.dir, "my repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s, %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("remote", "add", "origin", "git@github.com:owner/repo.git")
	write("file", "base\n")
	write("other", "old\n")
	write(".gitignore", "ignored\n")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@localhost", "commit", "-m", "base")
	write("other", "staged\n")
	git("add", "other")
	write("other", "dirty\n")
	write("private", "untracked before\n")
	p := &policy.Profile{Capabilities: policy.Caps{Shell: true}, NetworkTier: policy.NetworkAll}
	svc := &Service{Slots: w, Exec: w, Policy: func(context.Context, string, string) (*policy.Profile, error) { return p, nil }}
	t.Run("isolated worktree", func(t *testing.T) {
		repo, err := svc.NewWorktree(ctx, "user", "", "my repo")
		if err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(w.dir, repo)
		if b, err := os.ReadFile(filepath.Join(sub, "other")); err != nil || string(b) != "old\n" {
			t.Fatal(string(b), err)
		}
		fs, err := svc.Files(ctx, "user", "", repo, "OTH")
		if err != nil || len(fs) != 1 || fs[0] != "other" {
			t.Fatal(fs, err)
		}
		run := &agentsession.Run{ID: "isolated", Repository: repo}
		if err := os.WriteFile(filepath.Join(sub, "AGENTS.md"), []byte("run tests"), 0600); err != nil {
			t.Fatal(err)
		}
		if rules, err := svc.Instructions(ctx, "user", run); err != nil || rules != "AGENTS.md\nrun tests" {
			t.Fatal(rules, err)
		}
		if err := svc.Before(ctx, "user", run); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "file"), []byte("changed in checkout\n"), 0600); err != nil {
			t.Fatal(err)
		}
		delta := svc.After(ctx, "user", run)
		if err := svc.Commit(ctx, "user", run, delta, "checkout"); err != nil {
			t.Fatal(err)
		}
		if git("show", run.Git.Commit+":file") != "changed in checkout" || git("show", ":other") != "staged" || git("show", "HEAD:file") != "base" {
			t.Fatal("original disturbed")
		}
	})
	r := &agentsession.Run{ID: "abc", Repository: "my repo"}
	if err := svc.Before(ctx, "user", r); err != nil {
		t.Fatal(err)
	}
	if r.Git.Target != "main" || r.Git.Origin != "https://github.com/owner/repo" {
		t.Fatal(r.Git)
	}
	write("file", "changed\n")
	write("ignored", "secret")
	write("binary", "\x00\x01\x02")
	patch := svc.After(ctx, "user", r)
	if !bytes.Contains(patch, []byte("GIT binary patch")) || !bytes.Contains(patch, []byte("+changed")) || bytes.Contains(patch, []byte("private")) || bytes.Contains(patch, []byte("ignored")) {
		t.Fatalf("%+v %s", r.Git, patch)
	}
	if svc.Commit(ctx, "user", r, []byte("stale"), "no") == nil {
		t.Fatal("accepted different patch")
	}
	if err := svc.Commit(ctx, "user", r, patch, "one\ntwo"); err != nil {
		t.Fatal(err)
	}
	if git("rev-parse", "HEAD") != r.Git.Base || git("show", ":other") != "staged" || git("show", r.Git.Branch+":other") != "old" || git("show", r.Git.Commit+":file") != "changed" || git("diff", "--name-only") != "file\nother" {
		t.Fatal("contaminated index, branch or worktree")
	}
	r = &agentsession.Run{ID: "second", Repository: "my repo"}
	if err := svc.Before(ctx, "user", r); err != nil {
		t.Fatal(err)
	}
	write("file", "another\n")
	patch = svc.After(ctx, "user", r)
	if len(patch) == 0 || svc.Commit(ctx, "user", r, patch, "unsafe") == nil {
		t.Fatal("accepted overlapping baseline")
	}
	if len(git("branch", "--list", "roundpen-second")) > 0 {
		t.Fatal("created conflicting ref")
	}
	p.Capabilities.Shell = false
	if svc.Before(ctx, "user", r) == nil {
		t.Fatal("ignored revocation")
	}
}

func TestRejectInvalidInput(t *testing.T) {
	for _, repo := range []string{"", "..", "../escape", "a/../x", ".git", "a/.git/test", "/absolute", "x\n", "foo; echo", "'"} {
		if ValidRepository(repo) {
			t.Errorf("accepted %q", repo)
		}
	}
	for _, remote := range []string{"https://user:token@github.com/me/repo", "https://github.com/me/repo?x=token", "file:///a/b", "ssh://user:pw@example.org/repo/a"} {
		if origin(remote) != "" {
			t.Errorf("accepted %q", remote)
		}
	}
}
