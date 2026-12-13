package gitcred

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
	"github.com/RoundpenAI/roundpen/internal/workspace/sshfs"
)

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"https://git.eaxi.com/ttz/gem-vault.git": "git.eaxi.com",
		"git@git.eaxi.com:ttz/gem-vault.git":     "git.eaxi.com",
		"github.com":                             "github.com",
		"Git.Internal:3000":                      "git.internal:3000",
		"git.host:bad":                           "",
		"git.host\nextra":                        "",
		"user@example.org":                       "",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Fatalf("%q: got %q want %q", in, got, want)
		}
	}
}

type testCredentials []Cred

func (c testCredentials) bindings(_ context.Context, user string) ([]binding, error) {
	var out []binding
	for _, cred := range c {
		if cred.UserID == user {
			out = append(out, binding{cred.ID, cred.Host})
		}
	}
	return out, nil
}

func (c testCredentials) Get(_ context.Context, user, id string) (*Cred, error) {
	for _, cred := range c {
		if cred.ID == id && cred.UserID == user {
			return &cred, nil
		}
	}
	return nil, sql.ErrNoRows
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const secret = "test-pat-do-not-expose"

func testProxy() *Proxy {
	return &Proxy{baseURL: "https://roundpen.test", store: testCredentials{
		{ID: "one", UserID: "alice", Host: "github.com", Provider: ProviderGitHub, Token: secret},
		{ID: "two", UserID: "alice", Host: "private.test", Token: secret},
		{ID: "three", UserID: "other", Host: "gitlab.com", Token: secret},
	}}
}

func TestGitGrantsAreScopedAndRevocable(t *testing.T) {
	p := testProxy()
	profile := &policy.Profile{NetworkTier: policy.NetworkDevSites}
	ctx := policy.WithProfile(t.Context(), profile)
	env, revoke, err := p.ExecEnv(ctx, "alice", false)
	if err != nil || revoke == nil {
		t.Fatalf("grant: %v", err)
	}
	defer revoke()
	var token string
	for _, v := range env {
		if strings.Contains(v, secret) || strings.Contains(v, "private.test") || strings.Contains(v, "gitlab.com") {
			t.Fatalf("unexpected grant %q", v)
		}
		if v, ok := strings.CutPrefix(v, leaseHeader+": "); ok {
			token = v
		}
	}
	if token == "" || !strings.Contains(env["GIT_CONFIG_KEY_0"], "http://roundpen-git.invalid/_git/one/") {
		t.Fatal("missing proxy config")
	}
	remoteCalls := 0
	p.transport = testTransport(func(r *http.Request) (*http.Response, error) {
		remoteCalls++
		name, key, ok := r.BasicAuth()
		if !ok || name != "x-access-token" || key != secret || r.Header.Get("Cookie") != "" || r.Header.Get(leaseHeader) != "" || r.URL.Host != "github.com" || r.URL.Scheme != "https" {
			t.Fatal("unexpected upstream request")
		}
		// Redirect targets, bodies and cookies from an upstream must not reach Git.
		return &http.Response{Header: http.Header{"Location": []string{"https://redirect.invalid"}}, StatusCode: 302, Body: io.NopCloser(strings.NewReader(secret))}, nil
	})
	get := func(pr *policy.Profile, path string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://roundpen-git.invalid/_git/"+path, nil)
		r.Header.Set(leaseHeader, token)
		r.Header.Set("Cookie", "unused")
		w := httptest.NewRecorder()
		p.ServeProxy(w, r, pr)
		if w.Code != want || strings.Contains(w.Body.String(), secret) || w.Header().Get("Location") != "" {
			t.Fatalf("path=%s, status=%d, body=%s", path, w.Code, w.Body.String())
		}
	}
	const rpc = "one/proj/repo.git/info/refs?service=git-upload-pack"
	get(nil, rpc, 403)
	other := *profile
	get(&other, rpc, 403)
	get(profile, "two/proj/repo.git/info/refs?service=git-upload-pack", 403)
	get(profile, "three/proj/repo.git/info/refs?service=git-upload-pack", 403)
	get(profile, "one/user", 400)
	get(profile, "one/../other/info/refs?service=git-upload-pack", 400)
	get(profile, rpc+"&more=1", 400)
	get(&policy.Profile{NetworkTier: policy.NetworkNone}, rpc, 403)
	get(profile, "one/proj/repo.git/info/refs?service=git-receive-pack", 403)
	get(profile, rpc, 502)
	if env, _, err := p.ExecEnv(policy.WithProfile(t.Context(), &policy.Profile{NetworkTier: policy.NetworkNone}), "alice", false); err != nil || len(env) != 0 {
		t.Fatalf("unexpected no-network grant: %v", err)
	}
	p.store = testCredentials{}
	get(profile, rpc, 403)
	revoke()
	get(profile, rpc, 401)
	if remoteCalls != 1 {
		t.Fatalf("unexpected calls: %d", remoteCalls)
	}
}

func TestForbidPushFromExecAndAssistant(t *testing.T) {
	p := testProxy()
	for _, ctx := range []context.Context{t.Context(), policy.WithProfile(t.Context(), &policy.Profile{NetworkTier: policy.NetworkAll})} {
		env, revoke, err := p.ExecEnv(ctx, "alice", policy.FromContext(ctx) != nil)
		if err != nil {
			t.Fatal(err)
		}
		defer revoke()
		r := httptest.NewRequest("POST", "https://roundpen.test/_git/one/repo/git-receive-pack", strings.NewReader("pack"))
		for _, v := range env {
			if token, ok := strings.CutPrefix(v, leaseHeader+": "); ok {
				r.Header.Set(leaseHeader, token)
			}
		}
		r.Header.Set("Content-Type", "application/x-git-receive-pack-request")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("push status = %d", w.Code)
		}
	}
}

// Use a real Git client and git-http-backend with no external network or PAT.
func TestGitCloneViaProxy(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	env := []string{"HOME=" + root, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=http", "PATH=" + os.Getenv("PATH")}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			if ex, ok := err.(*exec.ExitError); ok {
				t.Fatalf("git %s: %v %s", args[0], ex, ex.Stderr)
			}
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	exe := filepath.Join(git("--exec-path"), "git-http-backend")
	if _, err := os.Stat(exe); err != nil {
		t.Skip("git-http-backend not installed")
	}
	git("init", "upstream")
	git("-C", "upstream", "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "fixture")
	p := testProxy()
	h := cgi.Handler{Path: exe, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=fixture"}}
	p.transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if _, key, ok := r.BasicAuth(); !ok || key != secret || r.URL.Host != "github.com" {
			t.Error("missing Git credentials")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result(), nil
	})
	mux := http.NewServeMux()
	mux.Handle(ProxyPath, p)
	srv := httptest.NewServer(auth.Middleware(storage.NewMemoryUserStore(), storage.NewMemorySessionStore())(mux))
	defer srv.Close()
	p.baseURL = srv.URL
	baseEnv := env
	e, release, err := p.ExecEnv(t.Context(), "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for k, v := range e {
		env = append(env, k+"="+v)
	}
	git("clone", "git@github.com:upstream", "copy")
	git("-C", "copy", "push", "origin", "HEAD:refs/heads/from-proxy")
	release()
	profile := &policy.Profile{NetworkTier: policy.NetworkDevSites}
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Hostname() != "roundpen-git.invalid" {
			t.Error("unexpected HTTP proxy target")
		}
		p.ServeProxy(w, r, profile)
	}))
	defer tunnel.Close()
	env = append(baseEnv, "http_proxy="+tunnel.URL)
	e, revoke, err := p.ExecEnv(policy.WithProfile(t.Context(), profile), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	defer revoke()
	for k, v := range e {
		env = append(env, k+"="+v)
	}
	git("-C", "copy", "fetch", "origin", "from-proxy")
	got := git("-C", "copy", "log", "-1", "--format=%s")
	if got != "fixture" {
		t.Fatalf("got %q", got)
	}
	cfg, err := os.ReadFile(filepath.Join(root, "copy", ".git", "config"))
	if err != nil || strings.Contains(string(cfg), secret) || strings.Contains(string(cfg), leaseHeader) || strings.Contains(string(cfg), srv.URL) {
		t.Fatalf("persisted grant or unexpected clone config: %v %s", err, cfg)
	}
}

type scriptRunner struct{}

func (scriptRunner) Run(ctx context.Context, script string, _ io.Reader) ([]byte, error) {
	return exec.CommandContext(ctx, "sh", "-c", script).CombinedOutput()
}

func TestCleanLegacyCredentials(t *testing.T) {
	for _, remote := range []bool{false, true} {
		root := filepath.Join(t.TempDir(), "root ' with spaces")
		ws := filepath.Join(root, "sandboxes", "user-alice", "workspace", ".roundpen")
		if err := os.MkdirAll(filepath.Join(ws, "git"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"env", "git/config", "git/env", "git/credentials", "git/project"} {
			if err := os.WriteFile(filepath.Join(ws, name), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		clean := func() error {
			if remote {
				return cleanWorkspace(t.Context(), &sshfs.FS{Root: root, Runner: scriptRunner{}}, "user-alice")
			}
			return cleanWorkspace(t.Context(), local.New(root), "user-alice")
		}
		for range 2 {
			if err := clean(); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"env", "git/env", "git/credentials", "git/config"} {
			if _, err := os.Stat(filepath.Join(ws, name)); !os.IsNotExist(err) {
				t.Errorf("legacy %s survived", name)
			}
		}
		if _, err := os.Stat(filepath.Join(ws, "git/project")); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "env"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(ws, ws+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, ws); err != nil {
			t.Fatal(err)
		}
		if err := clean(); err == nil {
			t.Error("expected link rejection")
		}
		if _, err := os.Stat(filepath.Join(outside, "env")); err != nil {
			t.Fatal(err)
		}
	}
}
