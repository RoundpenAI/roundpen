package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
)

const CodexID = "codex"
const MaxCodexAuth = 64 << 10

var (
	ErrCodexAuth    = errors.New("请导入使用 ChatGPT 登录 Codex 后生成的 auth.json，不支持 API Key")
	ErrCodexMissing = errors.New("请先导入个人 Codex auth.json")
	ErrCodexStore   = errors.New("无法读写 Codex 登录信息，请检查服务状态")
)

// Rebuild the CLI file from the ChatGPT fields only. Never import API keys
// or unrelated identity and provider settings from the browser.
func codexAuth(raw string) (string, error) {
	var auth struct {
		Mode   string `json:"auth_mode"`
		Key    string `json:"OPENAI_API_KEY,omitempty"`
		Tokens struct {
			ID      string `json:"id_token"`
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Account string `json:"account_id,omitempty"`
		} `json:"tokens"`
		LastRefresh *time.Time `json:"last_refresh,omitempty"`
	}
	if len(raw) > MaxCodexAuth || json.Unmarshal([]byte(raw), &auth) != nil || auth.Key != "" ||
		(auth.Mode != "" && auth.Mode != "chatgpt") || strings.TrimSpace(auth.Tokens.ID) == "" ||
		strings.TrimSpace(auth.Tokens.Access) == "" || strings.TrimSpace(auth.Tokens.Refresh) == "" {
		return "", ErrCodexAuth
	}
	auth.Mode = "chatgpt"
	file, err := json.Marshal(auth)
	if err != nil || len(file) > MaxCodexAuth {
		return "", ErrCodexAuth
	}
	return string(file), nil
}

func (a *Accounts) CodexConnected(ctx context.Context, owner string) (bool, error) {
	_, _, err := a.loadCodex(ctx, owner)
	if errors.Is(err, ErrCodexMissing) {
		return false, nil
	}
	return err == nil, err
}

func (a *Accounts) loadCodex(ctx context.Context, owner string) (string, string, error) {
	if a == nil || a.DB == nil || a.Box == nil || owner == "" {
		return "", "", ErrCodexStore
	}
	var sealed string
	err := a.DB.QueryRowContext(ctx, "SELECT auth FROM user_codex WHERE user_id=$1", owner).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrCodexMissing
	}
	if err != nil || !secretbox.IsSealed(sealed) {
		return "", "", ErrCodexStore
	}
	raw, err := a.Box.Open(sealed)
	if err != nil {
		return "", "", ErrCodexAuth
	}
	file, err := codexAuth(raw)
	return file, sealed, err
}

func (a *Accounts) SaveCodex(ctx context.Context, owner, raw string) error {
	return a.saveCodex(ctx, owner, raw, "")
}

func (a *Accounts) saveCodex(ctx context.Context, owner, raw, previous string) error {
	file, err := codexAuth(raw)
	if err != nil {
		return err
	}
	if a == nil || a.Box == nil || a.DB == nil || owner == "" {
		return ErrCodexStore
	}
	sealed, err := a.Box.Seal(file)
	if err != nil {
		return ErrCodexStore
	}
	if previous == "" {
		_, err = a.DB.ExecContext(ctx, `INSERT INTO user_codex(user_id,auth) VALUES ($1,$2)
 ON CONFLICT(user_id) DO UPDATE SET auth=excluded.auth`, owner, sealed)
	} else {
		// A late refresh must never restore a disconnected or replaced account.
		_, err = a.DB.ExecContext(ctx, "UPDATE user_codex SET auth=$2 WHERE user_id=$1 AND auth=$3", owner, sealed, previous)
	}
	if err != nil {
		return ErrCodexStore
	}
	return nil
}

func (a *Accounts) DisconnectCodex(ctx context.Context, owner string) error {
	if a == nil || a.DB == nil || owner == "" {
		return ErrCodexStore
	}
	_, err := a.DB.ExecContext(ctx, "DELETE FROM user_codex WHERE user_id=$1", owner)
	if err != nil {
		return ErrCodexStore
	}
	return nil
}
