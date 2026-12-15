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
