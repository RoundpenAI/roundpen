package skillruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"golang.org/x/time/rate"
)

// Only trusted local code declares a verifier and a use site. No API can read
// plaintext. The sealed payload includes its owner to prevent row substitution.
type Credential struct {
	ID       string                                       `json:"id"`
	Name     string                                       `json:"name"`
	Register string                                       `json:"register,omitempty"`
	Manage   string                                       `json:"manage,omitempty"`
	Help     string                                       `json:"help"`
	Verify   func(context.Context, string) error          `json:"-"`
	OnChange func(context.Context, *sql.Tx, string) error `json:"-"`
	host     Host
	limiter  *rate.Limiter
}
type envelope struct{ User, SKU, Provider, Value string }
type Binding struct {
	Key      string `json:"-"`
	Revision string `json:"revision,omitempty"`
}

func (h Host) Credential(spec Credential) *Credential {
	spec.host = h
	spec.limiter = rate.NewLimiter(rate.Every(6*time.Second), 4)
	return &spec
}

// Revision checks for a concurrent change after locking the owner's row.
// A missing credential has the empty revision.
func (c *Credential) Revision(ctx context.Context, tx *sql.Tx, user string) (string, error) {
	var rev string
	err := tx.QueryRowContext(ctx, "SELECT revision::text FROM skill_credentials WHERE user_id=$1 AND sku=$2 AND provider=$3", user, c.host.SKU, c.ID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return rev, err
}

func (c *Credential) Load(ctx context.Context, user string) (Binding, error) {
	var b Binding
	var raw string
	err := c.host.DB.QueryRowContext(ctx, `SELECT sealed,revision FROM skill_credentials WHERE user_id=$1 AND sku=$2 AND provider=$3`, user, c.host.SKU, c.ID).Scan(&raw, &b.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Binding{}, nil
	}
	if err != nil {
		return Binding{}, err
	}
	if c.host.Box == nil || !secretbox.IsSealed(raw) {
		return Binding{}, errors.New("invalid credential storage")
	}
	plain, err := c.host.Box.Open(raw)
	var env envelope
	if err != nil || json.Unmarshal([]byte(plain), &env) != nil || env.User != user || env.SKU != c.host.SKU || env.Provider != c.ID || env.Value == "" {
		return Binding{}, errors.New("cannot open credential")
	}
	b.Key = env.Value
	return b, nil
}
func (c *Credential) write(ctx context.Context, user, key string) error {
	tx, err := c.host.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT username FROM users WHERE username=$1 FOR UPDATE", user); err != nil {
		return err
	}
	if key == "" {
		var res sql.Result
		res, err = tx.ExecContext(ctx, "DELETE FROM skill_credentials WHERE user_id=$1 AND sku=$2 AND provider=$3", user, c.host.SKU, c.ID)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return nil
			}
		}
	} else {
		raw, _ := json.Marshal(envelope{user, c.host.SKU, c.ID, key})
		sealed, e := c.host.Box.Seal(string(raw))
		if e != nil {
			return e
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO skill_credentials(user_id,sku,provider,sealed) VALUES ($1,$2,$3,$4)
 ON CONFLICT(user_id,sku,provider) DO UPDATE SET sealed=excluded.sealed,revision=gen_random_uuid(),updated_at=now()`, user, c.host.SKU, c.ID, sealed)
	}
	if err != nil {
		return err
	}
	if c.OnChange != nil {
		if err = c.OnChange(ctx, tx, user); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (c *Credential) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	u := auth.GetUser(ctx)
	if u == nil || u.Username == "" || auth.GetSessionID(ctx) == "" {
		httpx.WriteErr(w, 403, "请在本机控制台登录后管理凭证")
		return
	}
	if r.Method != "GET" && (r.Header.Get("X-Skill-Credential") != "1" || r.Header.Get("Sec-Fetch-Site") == "cross-site") {
		httpx.WriteErr(w, 403, "请在本机控制台操作")
		return
	}
	switch r.Method {
	case "GET":
		var exists bool
		err := c.host.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM skill_credentials WHERE user_id=$1 AND sku=$2 AND provider=$3)", u.Username, c.host.SKU, c.ID).Scan(&exists)
		if err != nil {
			httpx.WriteErr(w, 503, "无法读取绑定状态")
			return
		}
		httpx.WriteJSON(w, 200, map[string]bool{"bound": exists})
		return
	case "PUT":
		var req struct{ Key string }
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
		if err != nil || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.Key) == "" || len(req.Key) > 1024 || strings.IndexFunc(req.Key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			httpx.WriteErr(w, 400, "请输入有效的 API Key")
			return
		}
		if c.host.Box == nil || !c.limiter.Allow() {
			httpx.WriteErr(w, 503, "暂时无法验证，请稍后重试")
			return
		}
		if c.Verify(ctx, req.Key) != nil {
			httpx.WriteErr(w, 422, "验证失败，请检查 Key、服务权限和网络。原有配置未更改。")
			return
		}
		if err = c.write(ctx, u.Username, req.Key); err != nil {
			httpx.WriteErr(w, 503, "凭证保存失败")
			return
		}
	case "DELETE":
		if err := c.write(ctx, u.Username, ""); err != nil {
			httpx.WriteErr(w, 503, "解绑失败")
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"bound": r.Method == "PUT"})
}
