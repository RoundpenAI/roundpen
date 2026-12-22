// Package rungit snapshots a single repository in the owner's Agent workspace.
package rungit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type Service struct {
	DevMirror string
	Slots     interface {
		EnsureAgent(context.Context, string) (*sandbox.Sandbox, error)
	}
	Exec interface {
		Exec(context.Context, string, sandbox.ExecRequest) (*sandbox.ExecResult, error)
	}
	Policy    policy.Loader
	Connected func(context.Context, string, string) bool
}

var (
	repoName = regexp.MustCompile(`^[\pL\pN_./ -]{1,240}$`)
	oid      = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
	host     = regexp.MustCompile(`^[a-zA-Z0-9.-]+(:[0-9]{1,5})?$`)
	project  = regexp.MustCompile(`^(/[a-zA-Z0-9._-]+){2,}$`)
	refName  = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,200}$`)
)

const maxPatch = 2 << 20

func ValidRepository(repo string) bool {
	if !repoName.MatchString(repo) || path.Clean(repo) != repo || path.IsAbs(repo) || strings.TrimSpace(repo) != repo {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(repo), "/") {
		if part == ".." || part == ".git" || part == ".roundpen" {
			return false
		}
	}
	return true
}

// Only record a displayable HTTPS project URL. Never persist credential material.
func origin(raw string) string {
	if strings.HasPrefix(raw, "git@") {
		raw = "ssh://git@" + strings.Replace(raw[4:], ":", "/", 1)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || !host.MatchString(u.Host) || (u.User != nil && (u.Scheme != "ssh" || u.User.String() != "git")) || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if !project.MatchString(name) || name != path.Clean(name) {
		return ""
	}
	if u.Scheme == "ssh" && u.Port() != "" {
		return ""
	}
	return "https://" + u.Host + name
}

// User input is passed only in argv. A private index preserves staged changes.
// Disable hooks, external filters and submodule recursion in the offline runner.
const setup = `
root=$(pwd -P)
cd "./$1"
case "$(pwd -P)/" in "$root/"*) ;; *) exit 1;; esac
# Only managed, detached checkouts may use a gitfile. Validate both
# pointers and the physical common directory before running Git.
dir=$(pwd -P)
gitdir="$dir/.git"
case "$1" in
 worktrees/rp-*)
  test "$dir" = "$root/$1" && test -f .git && test ! -L .git || exit 1
  name="${dir##*/}"
  gitdir=$(sed -n '1s/^gitdir: //p' .git)
  case "$gitdir" in "$root/"*/.git/worktrees/"$name") ;; *) exit 1;; esac
  test "$(cd "$gitdir" && pwd -P)" = "$gitdir" || exit 1
  test ! -L "$gitdir/gitdir" && test "$(cat "$gitdir/gitdir")" = "$dir/.git" || exit 1
  test ! -L "$gitdir/commondir" && test "$(cat "$gitdir/commondir")" = "../.." || exit 1
  ;;
 *) test -d .git && test ! -L .git || exit 1;;
esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GIT_DIR="$gitdir" GIT_WORK_TREE="$dir" GIT_INDEX_FILE="$tmp/index"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_NO_REPLACE_OBJECTS=1
g() {
 git -c core.hooksPath=/dev/null -c core.fsmonitor=false -c gc.auto=0 -c core.splitIndex=false -c submodule.recurse=false -c core.sparseCheckout=false "$@"
}
if g config --get-regexp '^filter\..*\.(clean|smudge|process)$' >/dev/null; then exit 1; fi
digest() {
 if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi
}
snapshot() {
 g read-tree HEAD &&
 g add -A -- . ':(exclude,top).roundpen' &&
 g write-tree
}
changes() {
 g diff --no-ext-diff --no-textconv --no-renames --no-color --binary --full-index --src-prefix=a/ --dst-prefix=b/ "$1" "$2" --
}
`

func (s *Service) execute(ctx context.Context, owner string, r *agentsession.Run, script string, args ...string) ([]byte, error) {
	return s.workspace(ctx, owner, r.SessionID, r.Repository, "", setup+script, args...)
}

// CheckAccess also gates saved-patch reviews, which need no running checkout.
func (s *Service) CheckAccess(ctx context.Context, owner, session, repo string) (*policy.Profile, error) {
	if s == nil || !ValidRepository(repo) {
		return nil, ErrInvalid
	}
	ctx = authz.WithActor(ctx, authz.Actor{Username: owner})
	p, err := s.Policy(ctx, owner, session)
	if err != nil || p == nil || !p.Capabilities.Shell || !policy.CheckDirectory(p, path.Join("/workspace", repo), "readwrite").Allowed {
		return nil, ErrAccess
	}
	return p, nil
}

// Local discovery, snapshots and commits run offline. For an explicit HTTPS
// clone, the owner's exact Git connection (including port) counts as a dev
// site for this operation only. Never extend the assistant's general allowlist.
func (s *Service) workspace(ctx context.Context, owner, session, repo, remoteHost, script string, args ...string) ([]byte, error) {
	if s == nil || !ValidRepository(repo) {
		return nil, errors.New("invalid workspace repository")
	}
	timeout := 45 * time.Second
	if remoteHost != "" {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+15*time.Second)
	defer cancel()
	ctx = authz.WithActor(ctx, authz.Actor{Username: owner})
	p, err := s.CheckAccess(ctx, owner, session, repo)
	if err != nil {
		return nil, err
	}
	profile := *p
	if remoteHost == "" {
		profile.NetworkTier = policy.NetworkNone
		profile.GitProxy = nil
	} else {
		if profile.NetworkTier != policy.NetworkDevSites && profile.NetworkTier != policy.NetworkAll {
			return nil, ErrAccess
		}
		if s.Connected == nil || !s.Connected(ctx, owner, remoteHost) {
			return nil, ErrAccess
		}
	}
	sb, err := s.Slots.EnsureAgent(ctx, owner)
	if err != nil || sb == nil {
		return nil, errors.New("agent workspace unavailable")
	}
	cmd := []string{"/usr/bin/env", "-i", "PATH=/usr/bin:/bin:/sbin", "LC_ALL=C", "/bin/sh", "-ec", script, "roundpen", repo}
	res, err := s.Exec.Exec(policy.WithProfile(ctx, &profile), sb.ID, sandbox.ExecRequest{Cmd: append(cmd, args...), WorkDir: "/workspace", Timeout: timeout})
	if err != nil || res == nil || res.ExitCode != 0 {
		return nil, errors.New("Git operation failed")
	}
	return res.Stdout, nil
}

func (s *Service) Before(ctx context.Context, owner string, r *agentsession.Run) error {
	out, err := s.execute(ctx, owner, r, `
g rev-parse --verify HEAD
snapshot
g symbolic-ref --quiet --short HEAD || echo
g config --get remote.origin.url || :
`)
	if err != nil {
		return err
	}
	parts := strings.SplitN(string(out), "\n", 4)
	if len(parts) != 4 || !oid.MatchString(parts[0]) || !oid.MatchString(parts[1]) {
		return errors.New("invalid Git snapshot")
	}
	r.Git.Base, r.Git.Before = parts[0], parts[1]
	if refName.MatchString(parts[2]) {
		r.Git.Target = parts[2]
	}
	r.Git.Origin = origin(strings.TrimSpace(parts[3]))
	return nil
}

func (s *Service) After(ctx context.Context, owner string, r *agentsession.Run) []byte {
	out, err := s.execute(ctx, owner, r, `
tree=$(snapshot)
echo "$tree"
changes "$2" "$tree" > "$tmp/patch"
head -c "$3" "$tmp/patch"
`, r.Git.Before, fmt.Sprint(maxPatch+1))
	hash, patch, ok := bytes.Cut(out, []byte("\n"))
	if err != nil || !ok || !oid.Match(hash) {
		r.Git.Issue = "snapshot"
		return nil
	}
	r.Git.After = string(hash)
	if len(patch) > maxPatch {
		r.Git.Issue = "large"
		return nil
	}
	return patch
}

// Apply just this delta to the original HEAD, not the user's staged or working tree.
// A byte-for-byte check rejects patches that would include unrelated changes.
func (s *Service) Commit(ctx context.Context, owner string, r *agentsession.Run, patch []byte, message string) error {
	g := &r.Git
	if len(patch) == 0 || !oid.MatchString(g.Base) || !oid.MatchString(g.Before) || !oid.MatchString(g.After) || g.Commit != "" || g.Issue != "" || !refName.MatchString(r.ID) {
		return errors.New("no eligible patch")
	}
	branch := "roundpen-" + r.ID
	out, err := s.execute(ctx, owner, r, `
changes "$2" "$3" > "$tmp/patch"
sethash=$(digest < "$tmp/patch")
test "${sethash%% *}" = "$5"
g read-tree "$4"
g apply --cached --binary --whitespace=nowarn "$tmp/patch"
tree=$(g write-tree)
changes "$4" "$tree" > "$tmp/result"
check=$(digest < "$tmp/result")
test "${check%% *}" = "$5"
commit=$(printf '%s\n' "$7" | g -c user.name=Roundpen -c user.email=roundpen@localhost commit-tree "$tree" -p "$4")
g update-ref "refs/heads/$6" "$commit" ""
echo "$commit"
`, g.Before, g.After, g.Base, fmt.Sprintf("%x", sha256.Sum256(patch)), branch, message)
	commit := strings.TrimSpace(string(out))
	if err != nil || !oid.MatchString(commit) {
		return errors.New("could not reproduce this patch on the original HEAD or create a new branch")
	}
	g.Branch, g.Commit = branch, commit
	return nil
}
