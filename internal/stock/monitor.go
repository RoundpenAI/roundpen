package stock

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/webpush"
	"golang.org/x/time/rate"
)

type Messenger interface {
	Destinations(context.Context, string) ([]imconnect.Destination, error)
	NotifyDestination(context.Context, string, string, string) error
}
type Monitor struct {
	IM     Messenger
	DB     *sql.DB
	Source *Service
	Owned  func(context.Context) bool
	Push   webpush.Notifier
}

const changedFeed = "行情凭证已变化，请重新查询并更新跟踪规则"
const watchPath = "/v1/me/skill-store/stock/watches"

func (m *Monitor) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+watchPath, m.serve)
	mux.HandleFunc("POST "+watchPath, m.serve)
}
func (m *Monitor) load(ctx context.Context, user string) ([]Watch, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT user_id,version,paused,config,snapshot FROM stock_watches
 WHERE CASE WHEN $1::text='' THEN NOT paused ELSE user_id=$1 END ORDER BY code`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Watch{}
	for rows.Next() {
		var w Watch
		var config, state []byte
		if err = rows.Scan(&w.user, &w.version, &w.Paused, &config, &state); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(config, &w.Config); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(state, &w.Snapshot); err != nil {
			return nil, err
		}
		items = append(items, w)
	}
	return items, rows.Err()
}

// Use only server-resolved securities, without accepting a client-supplied
// upstream symbol, price, currency, or financial reporting period.
func (s *Service) recent(user, code, revision string) *Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *Report
	for key, r := range s.cached {
		if !strings.HasPrefix(key, user+"\x00") {
			continue
		}
		if r.revision == revision && r.Code == code && r.Quote != nil && time.Since(r.Fetched) < 10*time.Minute && (latest == nil || r.Fetched.After(latest.Fetched)) {
			latest = r
		}
	}
	return latest
}

func (m *Monitor) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.GetUser(r.Context())
	if u == nil || u.Username == "" {
		httpx.WriteErr(w, 401, "请登录")
		return
	}
	ctx, user := r.Context(), u.Username
	if m.Source.key != nil && auth.GetSessionID(ctx) == "" {
		httpx.WriteErr(w, 403, "请在本机控制台登录后管理跟踪")
		return
	}
	if r.Method == "GET" {
		items, err := m.load(ctx, user)
		if err != nil {
			httpx.WriteErrOrInternal(w, r, err, nil)
			return
		}
		var destinations []imconnect.Destination
		if m.IM != nil && m.Owned(ctx) {
			destinations, _ = m.IM.Destinations(ctx, user)
		}
		httpx.WriteJSON(w, 200, map[string]any{"items": items, "destinations": destinations, "push": m.Push != nil && m.Push.HasSubscription(ctx, user)})
		return
	}
	var req struct {
		Action, Code string
		Consent      bool
		Rules
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || !(cnRE.MatchString(req.Code) || len(req.Code) == 5 && hkRE.MatchString(req.Code) || usRE.MatchString(req.Code)) {
		httpx.WriteErr(w, 400, "股票代码无效")
		return
	}
	if (req.Action == "save" || req.Action == "resume") && !m.Owned(ctx) {
		httpx.WriteErr(w, 403, "开启跟踪需要本机股票研究授权")
		return
	}
	var err error
	switch req.Action {
	case "save":
		if !req.Consent {
			httpx.WriteErr(w, 400, "请确认数据使用与提醒风险")
			return
		}
		if req.Destination != "" {
			allowed := false
			if m.IM != nil {
				targets, _ := m.IM.Destinations(ctx, user)
				for _, d := range targets {
					if req.Destination == d.ID {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				httpx.WriteErr(w, 409, "接收会话不可用，请重新选择")
				return
			}
		}
		req.Reason = strings.TrimSpace(req.Reason)
		if !req.valid() {
			httpx.WriteErr(w, 400, "请检查提醒条件和阈值")
			return
		}
		binding, e := m.Source.binding(ctx, user)
		if e != nil {
			httpx.WriteErr(w, 503, "无法读取凭证")
			return
		}
		rep := m.Source.recent(user, req.Code, binding.Revision)
		if rep == nil {
			httpx.WriteErr(w, 409, "请先重新查询行情再保存")
			return
		}
		if req.MA != "" && rep.Quote.MA20 == nil {
			httpx.WriteErr(w, 409, "该股票暂缺 20 日均线")
			return
		}
		err = m.save(ctx, user, rep, req.Rules)
		if errors.Is(err, errFeed) {
			httpx.WriteErr(w, 409, "行情来源已更改，请重新查询")
			return
		}
		if errors.Is(err, errLimit) {
			httpx.WriteErr(w, 409, "个人试验每个账号最多关注 10 只股票")
			return
		}
	case "pause", "resume":
		var version string
		if req.Action == "resume" {
			b, e := m.Source.binding(ctx, user)
			var rev string
			if e != nil || m.DB.QueryRowContext(ctx, "SELECT COALESCE(config->>'revision',''),version FROM stock_watches WHERE user_id=$1 AND code=$2", user, req.Code).Scan(&rev, &version) != nil || rev != b.Revision {
				httpx.WriteErr(w, 409, changedFeed)
				return
			}
		}
		// Resuming starts a fresh price baseline, so a pause cannot produce retroactive alerts.
		var updated sql.Result
		updated, err = m.DB.ExecContext(ctx, `UPDATE stock_watches SET paused=$3,version=gen_random_uuid(),
 snapshot=CASE WHEN $3 THEN snapshot ELSE snapshot-'last'-'issue' END WHERE user_id=$1 AND code=$2 AND paused<>$3 AND ($3 OR version::text=$4)`, user, req.Code, req.Action == "pause", version)
		if err == nil && req.Action == "resume" {
			if n, _ := updated.RowsAffected(); n == 0 {
				httpx.WriteErr(w, 409, "跟踪状态已变化，请刷新")
				return
			}
		}
	case "remove":
		_, err = m.DB.ExecContext(ctx, "DELETE FROM stock_watches WHERE user_id=$1 AND code=$2", user, req.Code)
	default:
		httpx.WriteErr(w, 400, "未知操作")
		return
	}
	if err != nil {
		httpx.WriteErrOrInternal(w, r, err, nil)
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

var errLimit = errors.New("too many watches")

func (m *Monitor) save(ctx context.Context, user string, rep *Report, rules Rules) error {
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT username FROM users WHERE username=$1 FOR UPDATE", user); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM stock_watches WHERE user_id=$1 AND code<>$2", user, rep.Code).Scan(&n); err != nil {
		return err
	}
	if n >= 10 {
		return errLimit
	}
	if m.Source.key != nil {
		rev, err := m.Source.key.Revision(ctx, tx, user)
		if err != nil {
			return err
		}
		if rev != rep.revision {
			return errFeed
		}
	}
	config, err := json.Marshal(Config{Security: rep.Security, Symbol: rep.symbol, Revision: rep.revision, Rules: rules})
	if err != nil {
		return err
	}
	initial := Snapshot{Last: compact(rep.Quote), Checked: rep.Fetched}
	if rep.Finance != nil {
		initial.Period = rep.Finance.End
	}
	state, err := json.Marshal(initial)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO stock_watches(user_id,code,config,snapshot) VALUES ($1,$2,$3,$4)
 ON CONFLICT(user_id,code) DO UPDATE SET config=excluded.config,paused=false,version=gen_random_uuid(),
 snapshot=(stock_watches.snapshot-'issue'-'deliveryIssue') || excluded.snapshot`, user, rep.Code, config, state)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type sample struct {
	q              *Quote
	f              *Finance
	quote, finance bool
}

func (m *Monitor) scan(ctx context.Context, now time.Time) error {
	items, err := m.load(ctx, "")
	if err != nil || len(items) == 0 || !m.Owned(ctx) {
		return err
	}
	started := time.Now()
	samples := map[string]*sample{}
	keyed := map[string]*rate.Limiter{}
	limiter := rate.NewLimiter(2, 1)
	for i := range items {
		w := &items[i]
		quote, finance := w.due(now.Add(time.Since(started)))
		if !quote && !finance {
			continue
		}
		// A TickFlow check requests one quote and one daily series. Pace
		// each account separately, then reload in case it was unbound.
		if quote && w.Revision != "" {
			if keyed[w.user] == nil {
				keyed[w.user] = rate.NewLimiter(rate.Every(15*time.Second), 1)
			}
			if err = keyed[w.user].Wait(ctx); err != nil {
				return err
			}
			var active bool
			if err = m.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM stock_watches WHERE user_id=$1 AND code=$2 AND version=$3 AND NOT paused)", w.user, w.Code, w.version).Scan(&active); err != nil {
				return err
			}
			if !active {
				continue
			}
		}
		b, e := m.Source.binding(ctx, w.user)
		if e != nil || b.Revision != w.Revision {
			_, err = m.DB.ExecContext(ctx, `UPDATE stock_watches SET paused=true, version=gen_random_uuid(),snapshot=jsonb_set(snapshot,'{issue}',to_jsonb($4::text)) WHERE user_id=$1 AND code=$2 AND version=$3`, w.user, w.Code, w.version, changedFeed)
			if err != nil {
				return err
			}
			continue
		}
		sampleKey := b.Revision + ":" + w.Symbol
		s := samples[sampleKey]
		if s == nil {
			s = &sample{}
			samples[sampleKey] = s
		}
		v := w.Security
		v.symbol = w.Symbol
		if quote && !s.quote {
			if err = limiter.Wait(ctx); err != nil {
				return err
			}
			s.q = m.Source.readQuote(ctx, b, v)
			s.quote = true
		}
		if finance && !s.finance {
			if err = limiter.Wait(ctx); err != nil {
				return err
			}
			s.f = m.Source.finance(ctx, v)
			s.finance = true
		}
		notify := w.observe(now.Add(time.Since(started)), quote, finance, s.q, s.f)
		if err = m.persist(ctx, w, notify); err != nil {
			return err
		}
	}
	return nil
}
func (m *Monitor) persist(ctx context.Context, w *Watch, notify bool) error {
	if notify {
		w.DeliveryIssue = ""
	}
	state, err := json.Marshal(w.Snapshot)
	if err != nil {
		return err
	}
	// Skip stale work when a rule was changed or stopped during a network call.
	var token string
	err = m.DB.QueryRowContext(ctx, `UPDATE stock_watches SET snapshot=$4,version=gen_random_uuid()
 WHERE user_id=$1 AND code=$2 AND version=$3 AND NOT paused RETURNING version`, w.user, w.Code, w.version, state).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !notify {
		return nil
	}
	if w.Destination != "" {
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		failed := m.IM == nil || m.IM.NotifyDestination(sendCtx, w.user, w.Destination, "Roundpen · 关注有更新，请登录本机，在股票研究的「我的关注」中查看。仅供研究，数据可能延迟。") != nil
		cancel()
		if failed {
			_, err = m.DB.ExecContext(ctx, `UPDATE stock_watches SET snapshot=jsonb_set(snapshot,'{deliveryIssue}',to_jsonb($4::text))
 WHERE user_id=$1 AND code=$2 AND version=$3`, w.user, w.Code, token, "会话通知未送达，请确认绑定并重新与助手对话")
			if err != nil {
				return err
			}
		}
	}
	if w.Push && m.Push != nil {
		pushCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		m.Push.Notify(pushCtx, w.user, webpush.Payload{Type: "stock", Title: "股票研究 · 关注有更新", Body: "打开我的关注查看本次变化和数据时间。", URL: "/store/stock"})
	}
	return nil
}
