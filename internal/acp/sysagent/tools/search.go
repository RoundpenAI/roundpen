package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

// RegisterSearch adds Glob and Grep tools (guest exec with implicit ensure).
func RegisterSearch(r *Registry, binder *AgentBinder) {
	if r == nil || binder == nil {
		return
	}
	r.Register(Tool{
		Name: "Glob",
		Description: "Find files by glob pattern in the Agent workspace (default root: selected repository or session cwd) or under a " +
			"granted host directory (absolute path, read-only). * ? [] match within a path segment, ** spans " +
			"directories; a pattern without / matches file names at any depth.",
		Parameters: objectSchema(map[string]any{
			"pattern": map[string]any{"type": "string", "description": "Glob pattern (e.g. **/*.ts)"},
			"path":    map[string]any{"type": "string", "description": "Search root (default: selected repository or session cwd; a granted host directory works too)"},
		}, "pattern"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Pattern string `json:"pattern"`
				Path    string `json:"path"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Pattern) == "" {
				return "", fmt.Errorf("pattern is required")
			}
			return binder.glob(ctx, actor, in.Pattern, in.Path)
		},
	})
	r.Register(Tool{
		Name:        "Grep",
		Description: "Search file contents with ripgrep in the Agent workspace.",
		Parameters: objectSchema(map[string]any{
			"pattern":          map[string]any{"type": "string", "description": "Regex pattern to search for"},
			"path":             map[string]any{"type": "string", "description": "Search root (default: selected repository or session cwd)"},
			"glob":             map[string]any{"type": "string", "description": "Optional file glob filter"},
			"case_insensitive": map[string]any{"type": "boolean", "description": "Case-insensitive search"},
			"output_mode":      map[string]any{"type": "string", "description": "content | files_with_matches | count (default content)"},
		}, "pattern"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Pattern         string `json:"pattern"`
				Path            string `json:"path"`
				Glob            string `json:"glob"`
				CaseInsensitive bool   `json:"case_insensitive"`
				OutputMode      string `json:"output_mode"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Pattern) == "" {
				return "", fmt.Errorf("pattern is required")
			}
			return binder.grep(ctx, actor, in.Pattern, in.Path, in.Glob, in.CaseInsensitive, in.OutputMode)
		},
	})
}

func (b *AgentBinder) resolveGuestAbs(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return b.DefaultCwd(), nil
	}
	rel, err := b.resolveRel(p)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return WorkspaceRoot, nil
	}
	return path.Join(WorkspaceRoot, rel), nil
}

func (b *AgentBinder) glob(ctx context.Context, actor Actor, pattern, root string) (string, error) {
	if abs, isHost, err := hostAbsPath(root); err != nil {
		return "", err
	} else if isHost {
		return b.globHost(ctx, actor, abs, pattern)
	}
	abs, err := b.resolveGuestAbs(root)
	if err != nil {
		return "", err
	}
	id, err := b.ensureID(ctx, actor)
	if err != nil {
		return "", err
	}
	script := `PATTERN="$1"; ROOT="$2"
if command -v rg >/dev/null 2>&1; then
  rg --files -g "$PATTERN" -- "$ROOT"
else
  python3 -I -c '
import os, sys, fnmatch
root, pattern = sys.argv[1:]
def matches(parts, pat):
    states = {0}
    for part in parts:
        for i, token in enumerate(pat):
            if i in states and token == "**": states.add(i+1)
        states = {i if pat[i]=="**" else i+1 for i in states if i<len(pat) and (pat[i]=="**" or fnmatch.fnmatchcase(part,pat[i]))}
    return len(pat) in states
def fail(err): raise err
for d, dirs, files in os.walk(root, onerror=fail):
    dirs[:] = [n for n in dirs if not n.startswith(".")]
    for n in files:
        f=os.path.join(d,n)
        if not n.startswith(".") and matches(os.path.relpath(f,root).split("/") if "/" in pattern else [n],pattern.split("/")): print(f)
' "$ROOT" "$PATTERN" || exit 2
fi`
	res, err := b.execResult(ctx, id, []string{"/bin/sh", "-c", script, "glob", pattern, abs}, WorkspaceRoot, defaultExecTimeout)
	if err != nil {
		return "", err
	}
	if res.ExitCode > 1 {
		return "", fmt.Errorf("glob failed: %s", truncateRunes(string(res.Stderr), 1024))
	}
	text := strings.TrimSpace(string(res.Stdout))
	if text == "" {
		return "No files matched.", nil
	}
	return truncateRunes(text, maxExecOutput), nil
}

func (b *AgentBinder) grep(ctx context.Context, actor Actor, pattern, root, fileGlob string, caseInsensitive bool, outputMode string) (string, error) {
	abs, err := b.resolveGuestAbs(root)
	if err != nil {
		return "", err
	}
	id, err := b.ensureID(ctx, actor)
	if err != nil {
		return "", err
	}
	mode := strings.TrimSpace(outputMode)
	if mode == "" {
		mode = "content"
	}
	script := `PATTERN="$1"; ROOT="$2"; GLOB="$3"; MODE="$4"; CI="$5"
if ! command -v rg >/dev/null 2>&1; then
  set -- -r -I -E -H --exclude-dir=.git
  case "$MODE" in
    files_with_matches) set -- "$@" -l ;;
    count) set -- "$@" -c ;;
    *) set -- "$@" -n ;;
  esac
  if [ "$CI" = "1" ]; then set -- "$@" -i; fi
  if [ -n "$GLOB" ]; then
    case "$GLOB" in *'/'*) echo "Install rg for path globs" >&2; exit 2;; esac
    set -- "$@" "--include=$GLOB"
  fi
  exec grep "$@" -- "$PATTERN" "$ROOT"
fi
set -- "$PATTERN" "$ROOT"
case "$MODE" in
  files_with_matches) set -- -l -- "$@" ;;
  count) set -- -c -- "$@" ;;
  *) set -- -n -- "$@" ;;
esac
if [ "$CI" = "1" ]; then set -- -i "$@"; fi
if [ -n "$GLOB" ]; then set -- -g "$GLOB" "$@"; fi
rg "$@"
`
	ci := "0"
	if caseInsensitive {
		ci = "1"
	}
	res, err := b.execResult(ctx, id, []string{"/bin/sh", "-c", script, "grep", pattern, abs, fileGlob, mode, ci}, WorkspaceRoot, defaultExecTimeout)
	if err != nil {
		return "", err
	}
	stdout := truncateRunes(string(res.Stdout), maxExecOutput)
	stderr := truncateRunes(string(res.Stderr), maxExecOutput)
	switch res.ExitCode {
	case 0:
		if strings.TrimSpace(stdout) == "" {
			return "No matches found.", nil
		}
		return stdout, nil
	case 1:
		return "No matches found.", nil
	case 127:
		return "", fmt.Errorf("rg is not available in the Agent workspace")
	default:
		if strings.Contains(stderr, "rg is not available") {
			return "", fmt.Errorf("rg is not available in the Agent workspace")
		}
		if stderr != "" {
			return "", fmt.Errorf("grep failed (exit %d): %s", res.ExitCode, stderr)
		}
		return "", fmt.Errorf("grep failed (exit %d)", res.ExitCode)
	}
}
