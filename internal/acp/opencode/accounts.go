package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

// Accounts stores a separate, encrypted OpenCode Console key per Roundpen user.
type Accounts struct {
	DB    *sql.DB
	Box   *secretbox.Box
	Items *settingitems.Catalog
}

var (
	ErrKey     = errors.New("OpenCode API Key 无效，请重新绑定")
	ErrPlan    = errors.New("此密钥没有可用的 OpenCode Go 订阅")
	ErrUsage   = errors.New("暂时无法验证 OpenCode Go 订阅，请稍后重试")
	ErrLimit   = errors.New("OpenCode Go 已达到使用上限，请等待额度恢复或手动选择免费模型")
	ErrMissing = errors.New("请先绑定自己的 OpenCode Go API Key")
	keyFormat  = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]{12,512}={0,2}$`)
)

type Meter struct {
	Status  string `json:"status"`
	Percent int    `json:"percent"`
}

type Usage struct {
	Rolling Meter `json:"rolling"`
	Weekly  Meter `json:"weekly"`
	Monthly Meter `json:"monthly"`
}

func (u Usage) Limited() bool {
	for _, m := range []Meter{u.Rolling, u.Weekly, u.Monthly} {
		if m.Status == "rate-limited" || m.Percent >= 100 {
			return true
		}
	}
	return false
}

var client = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}

// Check the official Go entitlement without making a billable model call.
// Never forward the upstream response body or Authorization header to clients.
func usage(ctx context.Context, key string, client *http.Client) (*Usage, error) {
	if !keyFormat.MatchString(key) {
		return nil, ErrKey
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://opencode.ai/inference/go/v1/usage", nil)
	if err != nil {
		return nil, ErrUsage
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "Roundpen/OpenCode")
	res, err := client.Do(req)
	if err != nil {
		return nil, ErrUsage
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return nil, ErrKey
	case http.StatusForbidden:
		return nil, ErrPlan
	case http.StatusOK:
	default:
		return nil, ErrUsage
	}
	var data struct{ Usage Usage }
	if json.NewDecoder(io.LimitReader(res.Body, 32768)).Decode(&data) != nil {
		return nil, ErrUsage
	}
	u := data.Usage
	for _, m := range []Meter{u.Rolling, u.Weekly, u.Monthly} {
		if (m.Status != "ok" && m.Status != "rate-limited") || m.Percent < 0 || m.Percent > 100 {
			return nil, ErrUsage
		}
	}
	return &u, nil
}

func (a *Accounts) Connect(ctx context.Context, owner, key string) (*Usage, error) {
	if a == nil || a.Box == nil || a.DB == nil || owner == "" {
		return nil, ErrUsage
	}
	u, err := usage(ctx, key, client)
	if err != nil {
		return nil, err
	}
	sealed, err := a.Box.Seal(key)
	if err != nil {
		return nil, ErrUsage
	}
	_, err = a.DB.ExecContext(ctx, `INSERT INTO user_opencode_go(user_id,api_key) VALUES ($1,$2)
 ON CONFLICT(user_id) DO UPDATE SET api_key=excluded.api_key`, owner, sealed)
	if err != nil {
		return nil, ErrUsage
	}
	return u, nil
}

func (a *Accounts) Disconnect(ctx context.Context, owner string) error {
	if a == nil || a.DB == nil {
		return ErrUsage
	}
	_, err := a.DB.ExecContext(ctx, "DELETE FROM user_opencode_go WHERE user_id=$1", owner)
	if err != nil {
		return ErrUsage
	}
	return nil
}

func (a *Accounts) Check(ctx context.Context, owner string) (string, *Usage, error) {
	if a == nil || a.Box == nil || a.DB == nil || owner == "" {
		return "", nil, ErrUsage
	}
	var sealed string
	err := a.DB.QueryRowContext(ctx, "SELECT api_key FROM user_opencode_go WHERE user_id=$1", owner).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrMissing
	}
	if err != nil || !secretbox.IsSealed(sealed) {
		return "", nil, ErrUsage
	}
	key, err := a.Box.Open(sealed)
	if err != nil {
		return "", nil, ErrKey
	}
	u, err := usage(ctx, key, client)
	if err != nil {
		return "", nil, err
	}
	return key, u, nil
}
