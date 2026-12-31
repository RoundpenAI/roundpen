package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RoundpenAI/roundpen/internal/devenv"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

const (
	defaultExecTimeout = 3 * time.Minute
	defaultBashYield   = 10 * time.Second
	maxBashYield       = 30 * time.Second
	minBashYield       = time.Second
	bashPollInterval   = 250 * time.Millisecond
	maxExecOutput      = 32 << 10
)

// AgentSlot starts the user's Cloud Agent environment.
type AgentSlot interface {
	EnsureAgent(ctx context.Context, userID string) (*sandbox.Sandbox, error)
}

// SandboxExec runs a command inside the agent workspace environment.
type SandboxExec interface {
	Exec(ctx context.Context, id string, req sandbox.ExecRequest) (*sandbox.ExecResult, error)
	WorkspaceHostPath(ctx context.Context, id string) (string, error)
}

// WorkspaceFiles reads and writes files in the agent workspace.
type WorkspaceFiles interface {
	ReadFile(ctx context.Context, id, relPath string) (io.ReadCloser, error)
	WriteFile(ctx context.Context, id, relPath string, r io.Reader) error
}

// AgentBinder runs shell and file tools in the user's Agent workspace.
type AgentBinder struct {
	Slots AgentSlot
	Exec  SandboxExec
	Files WorkspaceFiles
	// Host serves reads of granted host directories (NAS shares); nil disables them.
	Host HostFiles
	// Fnos optionally labels host paths via trim.file.convertPath (fnOS installs).
	Fnos FnosPaths
	// Cwd is the guest absolute default working directory (e.g. /workspace/projects/foo).
	// Empty means WorkspaceRoot (/workspace).
	Cwd string
	// Only shell requests use per-project tools. File tools and the assistant
	// runtime keep the base image environment.
	ProjectTools bool
}

// DefaultCwd returns the guest absolute directory used when Bash/Glob omit a path.
func (b *AgentBinder) DefaultCwd() string {
	if b == nil {
		return WorkspaceRoot
	}
	cwd := strings.TrimSpace(b.Cwd)
	if cwd == "" {
		return WorkspaceRoot
	}
	cwd = path.Clean(cwd)
	if cwd != WorkspaceRoot && !strings.HasPrefix(cwd, WorkspaceRoot+"/") {
		return WorkspaceRoot
	}
	return cwd
}

// resolveRel maps a tool path to a workspace-relative path using DefaultCwd.
func (b *AgentBinder) resolveRel(filePath string) (string, error) {
	return ResolveWorkspacePathFrom(b.DefaultCwd(), filePath)
}

func (b *AgentBinder) ensure(ctx context.Context, actor Actor) (*sandbox.Sandbox, error) {
	if b == nil || b.Slots == nil {
		return nil, fmt.Errorf("agent slot not configured")
	}
	if strings.TrimSpace(actor.Username) == "" {
		return nil, fmt.Errorf("username is required")
	}
	sb, err := b.Slots.EnsureAgent(ctx, actor.Username)
	if err != nil {
		return nil, fmt.Errorf("agent workspace is not available: %w", err)
	}
	if sb == nil || sb.ID == "" {
		return nil, fmt.Errorf("agent workspace is not available")
	}
	return sb, nil
}

func (b *AgentBinder) ensureID(ctx context.Context, actor Actor) (string, error) {
	sb, err := b.ensure(ctx, actor)
	if err != nil {
		return "", err
	}
	return sb.ID, nil
}

func (b *AgentBinder) exec(ctx context.Context, sbID string, cmd []string, workDir string, timeout time.Duration) (string, error) {
	res, err := b.execResult(ctx, sbID, cmd, workDir, timeout)
	if err != nil {
		return "", err
	}
	out := formatExecResult(res)
	if res.ExitCode != 0 {
		return out, fmt.Errorf("exit %d", res.ExitCode)
	}
	return out, nil
}

func (b *AgentBinder) execResult(ctx context.Context, sbID string, cmd []string, workDir string, timeout time.Duration) (*sandbox.ExecResult, error) {
	return b.execRequest(ctx, sbID, cmd, workDir, nil, timeout)
}

func (b *AgentBinder) execRequest(ctx context.Context, sbID string, cmd []string, workDir string, env map[string]string, timeout time.Duration) (*sandbox.ExecResult, error) {
	if b == nil || b.Exec == nil {
		return nil, fmt.Errorf("workspace exec not configured")
	}
	if timeout <= 0 {
		timeout = defaultExecTimeout
	}
	if workDir == "" {
		workDir = b.DefaultCwd()
	} else if !strings.HasPrefix(workDir, "/") {
		workDir = path.Join(b.DefaultCwd(), workDir)
	}
	merged := map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
	}
	for k, v := range env {
		merged[k] = v
	}
	var preview io.Writer
	if si := SessionInteractor(ctx); si != nil {
		preview = si.Preview
	}
	return b.Exec.Exec(ctx, sbID, sandbox.ExecRequest{Preview: preview,
		Cmd:     cmd,
		WorkDir: workDir,
		Env:     merged,
		Timeout: timeout,
	})
}

func formatExecResult(res *sandbox.ExecResult) string {
	if res == nil {
		return `{"exitCode":-1}`
	}
	payload := map[string]any{
		"exitCode": res.ExitCode,
		"stdout":   commandOutput(string(res.Stdout), maxExecOutput),
		"stderr":   commandOutput(string(res.Stderr), maxExecOutput),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprintf(`{"exitCode":%d}`, res.ExitCode)
	}
	return string(raw)
}

func commandOutput(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	left, right := maxBytes/2, len(s)-maxBytes/2
	for left > 0 && !utf8.RuneStart(s[left]) {
		left--
	}
	for right < len(s) && !utf8.RuneStart(s[right]) {
		right++
	}
	return fmt.Sprintf("%s\n[… %d bytes omitted …]\n%s", s[:left], right-left, s[right:])
}

func truncateRunes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max] + "…"
}

func (b *AgentBinder) shellCommand(command string) string {
	if b.ProjectTools {
		return devenv.ShellPrefix + command
	}
	return command
}

// RegisterShell adds the Bash tool (implicit agent-workspace ensure) plus the
// BashOutput and KillShell tools for background jobs it starts.
func RegisterShell(r *Registry, binder *AgentBinder) {
	if r == nil || binder == nil {
		return
	}
	r.Register(Tool{
		Name: "Bash",
		Description: "Run a shell command in the selected Git Run repository or the session working directory. " +
			"Use for git, builds, tests, and other command-line work. " +
			"Persistent agent shells include /home/roundpen/.local/bin in PATH. Prefer user installs there and keep managed toolchain shims intact. " +
			"The call waits briefly for the command to finish. If it is still running, Bash returns a job id and the command keeps going; " +
			"read it with BashOutput and stop it with KillShell. A new user message also ends the wait early. " +
			"Set run_in_background to return the job id immediately. The Browser cannot run shell commands.",
		Mutating: true,
		Parameters: objectSchema(map[string]any{
			"command":           map[string]any{"type": "string", "description": "Shell command (passed to /bin/sh -c)"},
			"purpose":           map[string]any{"type": "string", "enum": []string{"change", "test", "build", "check"}, "description": "For edits or artifact generation use change. For tests use test, compilation or bundling use build, other verification with assertions use check. Run changes and verification separately. Omit for exploration and servers."},
			"workdir":           map[string]any{"type": "string", "description": "Absolute path or path relative to the selected Git Run repository, otherwise the session cwd"},
			"timeout":           map[string]any{"type": "integer", "description": "Seconds to wait before returning a job id for a still-running command (default 10, max 30). Ignored when run_in_background is true."},
			"run_in_background": map[string]any{"type": "boolean", "description": "Start the command in the background and return a job id immediately (default false)"},
		}, "command"),
		Call: func(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
			var in struct {
				Command         string `json:"command"`
				WorkDir         string `json:"workdir"`
				Timeout         int    `json:"timeout"`
				RunInBackground bool   `json:"run_in_background"`
			}
			if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Command) == "" {
				return "", fmt.Errorf("command is required")
			}
			if in.RunInBackground {
				return binder.startBackground(ctx, actor, in.Command, in.WorkDir)
			}
			return binder.runYielding(ctx, actor, in.Command, in.WorkDir, bashYield(in.Timeout))
		},
	})
	registerBackground(r, binder)
}
