package rungit

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/vcs"
)

var (
	ErrAccess   = errors.New("Git access denied by workspace permissions or connection settings")
	ErrInvalid  = errors.New("invalid remote repository")
	ErrConflict = errors.New("repository destination already exists")
)

type Repository struct {
	Path   string `json:"path"`
	Origin string `json:"origin,omitempty"`
}

// find does not follow symlinks. Match the snapshot runner's requirements
// (real .git directory and an existing HEAD) and keep filenames NUL-delimited.
const discoverScript = `
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_NO_REPLACE_OBJECTS=1
find . -maxdepth 12 -type d \( -name .roundpen -o -name node_modules -o -name .venv -o -name .cache -o -name .rp-clone-\* \) -prune -o \
  \( -type d -name .git -o -type f -path './worktrees/rp-*/.git' \) -prune -exec sh -c '
    for dir do
      if [ -f "$dir" ]; then printf "%s\0\0" "$dir"; continue; fi
      git --git-dir="$dir" rev-parse --verify -q "HEAD^{commit}" >/dev/null 2>&1 || continue
      url=$(git config --no-includes --file "$dir/config" --get remote.origin.url 2>/dev/null || :)
      printf "%s\0%s\0" "$dir" "$url"
    done
  ' roundpen {} + 2>/dev/null | head -c 524288
`

func (s *Service) Repositories(ctx context.Context, owner, session string) ([]Repository, error) {
	raw, err := s.workspace(ctx, owner, session, ".", "", discoverScript)
	if err != nil {
		return nil, err
	}
	repos := make([]Repository, 0)
	for len(raw) != 0 && len(repos) < 500 {
		dir, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			break
		}
		remote, rest, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			break
		}
		raw = rest
		name := strings.TrimPrefix(strings.TrimSuffix(string(dir), "/.git"), "./")
		if ValidRepository(name) {
			repos = append(repos, Repository{Path: name, Origin: origin(string(remote))})
		}
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].Path < repos[j].Path })
	return repos, nil
}

// Stage in a private sibling, then publish without replacing existing files.
// Use only the guest credential store, ignoring local config and URL rewrites.
const cloneScript = `
export HOME=/home/roundpen GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_ALLOW_PROTOCOL=https
root=$(pwd -P)
dest=$1
url=$2
IFS=/
set -f
for part in ${dest%/*}; do
  if [ ! -e "$part" ]; then mkdir -- "$part" || exit 1; fi
  test -d "$part" && test ! -L "$part" || exit 1
  cd -P "./$part"
  case "$(pwd -P)/" in "$root/"*) ;; *) exit 1;; esac
done
unset IFS
name=${dest##*/}
if [ -e "$name" ] || [ -L "$name" ]; then
  if [ -d "$name/.git" ] && [ ! -L "$name" ] && [ ! -L "$name/.git" ] &&
     git --git-dir="$name/.git" rev-parse --verify -q HEAD >/dev/null; then
    git config --no-includes --file "$name/.git/config" --get remote.origin.url || :
  fi
  exit 0
fi
tmp=$(mktemp -d .rp-clone-XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
git -c core.hooksPath=/dev/null -c http.followRedirects=false \
  -c "credential.helper=store --file /home/roundpen/.roundpen/git/credentials" \
  clone --no-recurse-submodules -- "$url" "$tmp"
git --git-dir="$tmp/.git" rev-parse --verify -q HEAD >/dev/null
mv -nT -- "$tmp" "$name"
test ! -e "$tmp" || exit 1
printf "%s\n" "$url"
`

func (s *Service) Clone(ctx context.Context, owner, session, host, fullName string) (string, error) {
	url := vcs.HTTPSCloneURL(host, fullName)
	dest := "repos/" + strings.ReplaceAll(host, ":", "_") + "/" + fullName
	if url == "" || !ValidRepository(dest) {
		return "", ErrInvalid
	}
	out, err := s.workspace(ctx, owner, session, dest, host, cloneScript, url)
	if err != nil {
		return "", err
	}
	if origin(strings.TrimSpace(string(out))) != "https://"+host+"/"+fullName {
		return "", ErrConflict
	}
	return dest, nil
}
