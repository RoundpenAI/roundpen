package rungit

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/google/uuid"
)

// NewWorktree materializes HEAD, never copying uncommitted or ignored files.
// It shares Git objects/refs, not the working directory or index.
func (s *Service) NewWorktree(ctx context.Context, owner, session, repo string) (string, error) {
	if repo == "." || strings.HasPrefix(repo, "worktrees/") {
		return "", ErrInvalid
	}
	dest := "worktrees/rp-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := s.CheckAccess(ctx, owner, session, dest); err != nil {
		return "", err
	}
	_, err := s.execute(ctx, owner, &agentsession.Run{SessionID: session, Repository: repo}, `
test "$dir" = "$root/$1" || exit 1
mkdir -p "$root/worktrees"
test ! -L "$root/worktrees" || exit 1
test ! -e "$root/$2" && test ! -L "$root/$2" || exit 1
unset GIT_INDEX_FILE GIT_DIR GIT_WORK_TREE
g worktree add --detach --quiet "$root/$2" HEAD
`, dest)
	if err != nil {
		return "", err
	}
	return dest, nil
}

// Only list tracked names. No file content is sent with a mention.
func (s *Service) Files(ctx context.Context, owner, session, repo, query string) ([]string, error) {
	out, err := s.execute(ctx, owner, &agentsession.Run{SessionID: session, Repository: repo}, `
g read-tree HEAD
g ls-files -z | head -c 2097152
`)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for len(out) > 0 && len(files) < 12 {
		file, rest, ok := bytes.Cut(out, []byte{0})
		if !ok {
			break
		}
		out = rest
		name := string(file)
		if len(file) <= 512 && utf8.Valid(file) && !strings.ContainsAny(name, "\r\n\t") && strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
			files = append(files, name)
		}
	}
	return files, nil
}

// Read only the root rules explicitly enabled by the owner for this Run.
func (s *Service) Instructions(ctx context.Context, owner string, run *agentsession.Run) (string, error) {
	data, err := s.execute(ctx, owner, run, `
for f in AGENTS.override.md AGENTS.md; do
 test -f "$f" && test ! -L "$f" || continue
 printf '%s\n' "$f"
 head -c 16385 "$f"
 break
done
`)
	if err != nil {
		return "", err
	}
	name, body, ok := bytes.Cut(data, []byte("\n"))
	if !ok {
		return "", nil
	}
	if len(body) > 16384 || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return "", errors.New("repository instructions must be UTF-8 text up to 16 KiB")
	}
	return string(name) + "\n" + string(body), nil
}
