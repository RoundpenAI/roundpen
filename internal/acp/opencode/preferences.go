package opencode

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Empty selections keep the existing System Agent. A configured executor
// must fail closed on entitlement or availability errors.
type Preferences struct {
	Routine string `json:"routine"`
	Worker  string `json:"worker"`
}

func (p Preferences) valid() bool {
	return (p.Routine == "" || Valid(p.Routine)) && (p.Worker == "" || Valid(p.Worker))
}

func (a *Accounts) Preferences(ctx context.Context, owner string) (Preferences, error) {
	var p Preferences
	if a == nil || a.DB == nil || owner == "" {
		return p, ErrUsage
	}
	err := a.DB.QueryRowContext(ctx, "SELECT routine,worker FROM user_opencode_preferences WHERE user_id=$1", owner).Scan(&p.Routine, &p.Worker)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{}, nil
	}
	if err != nil || !p.valid() {
		return Preferences{}, errors.New("无法读取 OpenCode 后台设置")
	}
	return p, nil
}

func (a *Accounts) SavePreferences(ctx context.Context, owner string, p Preferences) error {
	if !p.valid() || a == nil || a.DB == nil || owner == "" {
		return errors.New("OpenCode 后台设置无效")
	}
	prev, err := a.Preferences(ctx, owner)
	if err != nil {
		return err
	}
	if p.Routine != prev.Routine && strings.HasPrefix(p.Routine, GoID+"/") || p.Worker != prev.Worker && strings.HasPrefix(p.Worker, GoID+"/") {
		_, u, err := a.Check(ctx, owner)
		if err != nil {
			return err
		}
		if u.Limited() {
			return ErrLimit
		}
	}
	_, err = a.DB.ExecContext(ctx, `INSERT INTO user_opencode_preferences(user_id,routine,worker) VALUES($1,$2,$3)
 ON CONFLICT(user_id) DO UPDATE SET routine=excluded.routine,worker=excluded.worker`, owner, p.Routine, p.Worker)
	if err != nil {
		return errors.New("保存 OpenCode 设置失败")
	}
	return nil
}

// ChatExecutor only preselects a provider in the web composer. Implicit
// prompts (including browser handoffs) must not be routed to a personal plan.
func (a *Accounts) ChatExecutor(ctx context.Context, owner string) (string, error) {
	if a == nil || a.DB == nil || owner == "" {
		return "", ErrUsage
	}
	var executor string
	err := a.DB.QueryRowContext(ctx, "SELECT chat FROM user_opencode_preferences WHERE user_id=$1", owner).Scan(&executor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || (executor != "" && executor != CodexID && !Valid(executor) && !IsSystem(executor)) {
		return "", errors.New("无法读取 OpenCode 对话设置")
	}
	return executor, nil
}

// SaveChatExecutor never overwrites routine/worker preferences, including
// when a user has an older version of the settings form open in another tab.
func (a *Accounts) SaveChatExecutor(ctx context.Context, owner, executor string) error {
	if a == nil || a.DB == nil || owner == "" {
		return errors.New("OpenCode 对话设置无效")
	}
	if executor != "" {
		if err := a.ValidateChat(owner, executor); err != nil {
			return err
		}
	}
	if executor == CodexID {
		if _, _, err := a.loadCodex(ctx, owner); err != nil {
			return err
		}
	}
	if strings.HasPrefix(executor, GoID+"/") {
		_, u, err := a.Check(ctx, owner)
		if err != nil {
			return err
		}
		if u.Limited() {
			return ErrLimit
		}
	}
	_, err := a.DB.ExecContext(ctx, `INSERT INTO user_opencode_preferences(user_id,chat) VALUES ($1,$2)
 ON CONFLICT (user_id) DO UPDATE SET chat=excluded.chat`, owner, executor)
	if err != nil {
		return errors.New("保存 OpenCode 对话设置失败")
	}
	return nil
}
