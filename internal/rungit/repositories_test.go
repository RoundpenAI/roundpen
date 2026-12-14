package rungit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

func makeRepo(t *testing.T, dir, url string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"-c", "user.name=Test", "-c", "user.email=test@localhost", "commit", "--allow-empty", "-m", "first"},
		{"remote", "add", "origin", url},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s, %v", args, out, err)
		}
	}
}

func TestDiscoverWorkspaceRepositories(t *testing.T) {
	w := testWorkspace{t.TempDir(), t}
	makeRepo(t, w.dir, "git@github.com:org/root.git")
	makeRepo(t, filepath.Join(w.dir, "projects", "测试 repo"), "https://name:secret@github.com/org/private.git")
	makeRepo(t, filepath.Join(w.dir, "node_modules", "skip"), "https://github.com/org/skip.git")
	if err := os.Symlink(w.dir, filepath.Join(w.dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w.dir, "empty", ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Slots: w, Exec: w, Policy: func(_ context.Context, owner, session string) (*policy.Profile, error) {
		return &policy.Profile{Capabilities: policy.Caps{Shell: owner == "user" && session == "allowed"}, NetworkTier: policy.NetworkAll}, nil
	}}
	got, err := svc.Repositories(t.Context(), "user", "allowed")
	want := []Repository{{Path: ".", Origin: "https://github.com/org/root"}, {Path: "projects/测试 repo"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("repositories: %+v, %v", got, err)
	}
	if _, err := svc.Repositories(t.Context(), "user", "forbidden"); !errors.Is(err, ErrAccess) {
		t.Fatalf("no shell: %v", err)
	}
}

type cloneWorkspace struct {
	testWorkspace
	remote string
	from   string
}

func (w cloneWorkspace) Exec(ctx context.Context, id string, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	if policy.FromContext(ctx).NetworkTier != policy.NetworkDevSites || req.Cmd[len(req.Cmd)-1] != w.remote {
		w.t.Fatal("unexpected clone command or network permissions")
	}
	// For a fresh checkout, substitute a local fixture only after the service
	// has authorized the exact HTTPS destination. Existing paths need no fetch.
	if w.from != "" {
		script := strings.Replace(cloneScript, "GIT_ALLOW_PROTOCOL=https", "GIT_ALLOW_PROTOCOL=file", 1)
		script = strings.Replace(script, "git -c core.hooksPath", `git -c "url.file://$3.insteadOf=$url" -c core.hooksPath`, 1)
		if runtime.GOOS == "darwin" {
			script = strings.Replace(script, "mv -nT", "mv -n", 1)
		}
		i := slices.Index(req.Cmd, cloneScript)
		if i < 0 {
			w.t.Fatal("missing clone script")
		}
		req.Cmd[i] = script
		req.Cmd = append(req.Cmd, w.from)
	}
	return w.testWorkspace.Exec(policy.WithProfile(ctx, &policy.Profile{NetworkTier: policy.NetworkNone}), id, req)
}

func TestCloneReusesOnlyMatchingDestinations(t *testing.T) {
	w := cloneWorkspace{testWorkspace: testWorkspace{t.TempDir(), t}, remote: "https://gitlab.com/team/sub/app.git"}
	p := &policy.Profile{Capabilities: policy.Caps{Shell: true}, NetworkTier: policy.NetworkDevSites}
	s := &Service{Slots: w, Exec: w, Policy: func(context.Context, string, string) (*policy.Profile, error) { return p, nil },
		Connected: func(_ context.Context, user, host string) bool { return user == "user" && host == "gitlab.com" }}
	clone := func(host, name string) (string, error) { return s.Clone(t.Context(), "user", "session", host, name) }
	const name = "team/sub/app"
	const dest = "repos/gitlab.com/" + name
	if _, err := clone("github.com", name); !errors.Is(err, ErrAccess) {
		t.Fatal("accepted a disconnected host")
	}
	for _, invalid := range []string{"a/../../outside", "a/.git/hooks", "user/repo?q=secret", "/absolute", "a/.roundpen"} {
		if _, err := clone("gitlab.com", invalid); err == nil {
			t.Fatal(invalid)
		}
	}
	p.NetworkTier = policy.NetworkNone
	if _, err := clone("gitlab.com", name); !errors.Is(err, ErrAccess) {
		t.Fatal("allowed offline clone")
	}
	p.NetworkTier = policy.NetworkDevSites
	dir := filepath.Join(w.dir, dest)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mine"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := clone("gitlab.com", name); !errors.Is(err, ErrConflict) {
		t.Fatalf("occupied destination: %v", err)
	}
	makeRepo(t, dir, "git@gitlab.com:team/sub/app.git")
	if got, err := clone("gitlab.com", name); err != nil || got != dest {
		t.Fatalf("matching repository: %q %v", got, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "mine")); err != nil || string(b) != "keep" {
		t.Fatal("overwrote existing files")
	}
}

func TestCloneAndDiscover(t *testing.T) {
	const host = "git.example.test:8443"
	const name = "group/sub/app"
	const dest = "repos/git.example.test_8443/" + name
	w := cloneWorkspace{testWorkspace{t.TempDir(), t}, "https://" + host + "/" + name + ".git", t.TempDir()}
	makeRepo(t, w.from, "https://github.com/example/base.git")
	p := &policy.Profile{Capabilities: policy.Caps{Shell: true}, NetworkTier: policy.NetworkDevSites}
	connected := true
	svc := &Service{Slots: w, Exec: w,
		Policy: func(context.Context, string, string) (*policy.Profile, error) { return p, nil },
		Connected: func(_ context.Context, user, h string) bool {
			return connected && user == "user" && h == host
		},
	}
	denied := func(user, h string) {
		t.Helper()
		if _, err := svc.Clone(t.Context(), user, "session", h, name); !errors.Is(err, ErrAccess) {
			t.Fatalf("expected clone denied for %s on %s, got %v", user, h, err)
		}
	}
	denied("other", host)
	denied("user", "git.example.test")
	denied("user", "sub."+host)
	p.NetworkTier = policy.NetworkAll
	denied("user", "other.example.test")
	p.NetworkTier = policy.NetworkNone
	denied("user", host)
	p.NetworkTier = policy.NetworkDevSites
	if got, err := svc.Clone(t.Context(), "user", "session", host, name); err != nil || got != dest {
		t.Fatalf("clone: %v %q", err, got)
	}
	connected = false
	denied("user", host)
	if policy.CheckNetwork(p, "https://"+host).Allowed {
		t.Fatal("clone changed the session's network permissions")
	}
	svc.Exec = w.testWorkspace
	repos, err := svc.Repositories(t.Context(), "user", "session")
	if err != nil || len(repos) != 1 || repos[0].Path != dest || repos[0].Origin != "https://"+host+"/"+name {
		t.Fatalf("after clone: %+v, %v", repos, err)
	}
}
