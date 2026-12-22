package opencode

import (
	"context"
	_ "embed"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

//go:embed codex.sh
var codexGuest string

func codexCommand(home, action string) []string {
	return []string{"/usr/bin/env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "/bin/sh", "-c", codexGuest, "roundpen", home, action}
}

// A single personal refresh token cannot safely rotate in two CLIs at once.
var runningCodex sync.Map

type CodexSession struct {
	Provider     providers.Provider
	Cwd, Prelude string
	SyncLogin    func() error
	Close        func() error
}

// PrepareCodex keeps the login off argv, the persistent sandbox home and
// the checkout. The CLI can rotate tokens, so sync before closing its stdin.
func (a *Accounts) PrepareCodex(ctx context.Context, sb sandbox.Manager, id, owner string) (*CodexSession, error) {
	if _, busy := runningCodex.LoadOrStore(owner, true); busy {
		return nil, errors.New("你的 Codex 正在运行，请等待当前任务结束")
	}
	var started bool
	defer func() {
		if !started {
			runningCodex.Delete(owner)
		}
	}()
	if _, _, err := a.loadCodex(ctx, owner); err != nil {
		return nil, err
	}
	result, err := sb.Exec(ctx, id, sandbox.ExecRequest{WorkDir: "/tmp", Cmd: codexCommand(ChatDirectory(), "prepare"), Timeout: 15 * time.Minute})
	if err != nil || result == nil || result.ExitCode != 0 {
		return nil, errors.New("Codex 准备失败，请检查沙箱能否访问 npm 以及剩余磁盘空间")
	}
	file, sealed, err := a.loadCodex(ctx, owner)
	if err != nil {
		return nil, err
	}
	home := ChatDirectory()
	cmd := codexCommand(home, "run")
	provider := providers.Provider{ID: CodexID, Name: "Codex", Enabled: true, Mode: "stdio", Command: cmd[0], Args: cmd[1:]}
	syncLogin := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		res, err := sb.Exec(ctx, id, sandbox.ExecRequest{WorkDir: "/tmp", Cmd: []string{"/usr/bin/head", "-c", strconv.Itoa(MaxCodexAuth + 1), home + "/.codex/auth.json"}, Timeout: 4 * time.Second})
		if err != nil || res == nil || res.ExitCode != 0 {
			return ErrCodexStore
		}
		updated, err := codexAuth(string(res.Stdout))
		if err != nil {
			return err
		}
		if updated == file {
			return nil
		}
		return a.saveCodex(ctx, owner, updated, sealed)
	}
	started = true
	return &CodexSession{Provider: provider, Cwd: home + "/task", Prelude: file + "\n", SyncLogin: syncLogin, Close: func() error {
		defer runningCodex.Delete(owner)
		return CleanupCodex(ctx, sb, id, home)
	}}, nil
}

// A killed shell cannot run its EXIT trap. Remove only this Run's
// server-generated temporary directory, also on failed ACP initialization.
func CleanupCodex(ctx context.Context, sb sandbox.Manager, id, home string) error {
	if !isolated(home) {
		return errors.New("invalid Codex home")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	res, err := sb.Exec(ctx, id, sandbox.ExecRequest{WorkDir: "/tmp", Cmd: []string{"/bin/rm", "-rf", "--", home}, Timeout: 8 * time.Second})
	if err != nil || res == nil || res.ExitCode != 0 {
		return errors.New("Codex 临时目录清理失败")
	}
	return nil
}
