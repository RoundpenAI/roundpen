package tracker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/webpush"
	"github.com/google/uuid"
)

type messenger interface {
	Destinations(context.Context, string) ([]imconnect.Destination, error)
	NotifyDestination(context.Context, string, string, string) error
}
type service struct {
	skillruntime.Host
	im   messenger
	feed *feed
}

func Modules() []skillruntime.Module {
	var modules []skillruntime.Module
	for sku := range sources {
		modules = append(modules, skillruntime.Module{SKU: sku, Setup: func(h skillruntime.Host) skillruntime.Extension {
			s := &service{h, h.IM, newFeed(h.SKU)}
			path := "/v1/me/skill-store/" + h.SKU
			for _, route := range []string{"GET " + path + "/sources", "GET " + path + "/tracking", "POST " + path + "/tracking"} {
				h.Mux.Handle(route, s)
			}
			return skillruntime.Extension{Panel: "tracker", Features: []string{"sources", "deadlines"}, Jobs: []skillruntime.Job{{Name: "reminders", Every: time.Minute, Check: s.scan}}}
		}})
	}
	return modules
}

type settings struct {
	Kind        string     `json:"kind"`
	Label       string     `json:"label"`
	Due         *time.Time `json:"due,omitempty"`
	Lead        int        `json:"lead,omitempty"` // minutes
	Destination string     `json:"destination,omitempty"`
	Push        bool       `json:"push"`
}
type notice struct {
	Time  time.Time `json:"time"`
	Text  string    `json:"text"`
	Entry *Entry    `json:"entry,omitempty"`
}
type rule struct {
	settings
	ID             string     `json:"id"`
	State          string     `json:"state"`
	Checked        *time.Time `json:"checked,omitempty"`
	Issue          string     `json:"issue,omitempty"`
	Delivery       string     `json:"delivery,omitempty"`
	Notices        []notice   `json:"notices,omitempty"`
	seen           []string
	owner, version string
	next           time.Time
}

// Encrypt the rule, personal filters, notification destination and history together.
type envelope struct {
	SKU, Owner string
	Rule       *rule
	Seen       []string
}

func (s *service) seal(r *rule) (string, error) {
	raw, err := json.Marshal(envelope{s.SKU, r.owner, r, r.seen})
	if err != nil {
		return "", err
	}
	return s.Box.Seal(string(raw))
}
func (s *service) load(ctx context.Context, user string, now time.Time) ([]*rule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,user_id,sealed,version,next_check FROM skill_tracking
 WHERE sku=$1 AND CASE WHEN $2::text='' THEN active AND next_check<=$3 ELSE user_id=$2 END
 ORDER BY next_check,id LIMIT 200`, s.SKU, user, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*rule{}
	for rows.Next() {
		var id, owner, sealed, version string
		var next time.Time
		if err = rows.Scan(&id, &owner, &sealed, &version, &next); err != nil {
			return nil, err
		}
		var env envelope
		raw, e := s.Box.Open(sealed)
		if !secretbox.IsSealed(sealed) || e != nil || json.Unmarshal([]byte(raw), &env) != nil || env.SKU != s.SKU || env.Owner != owner || env.Rule == nil || env.Rule.ID != id {
			if user == "" {
				continue
			}
			return nil, errors.New("invalid skill record")
		}
		r := env.Rule
		r.owner, r.version, r.next, r.seen = owner, version, next, env.Seen
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *service) persist(ctx context.Context, r *rule) error {
	sealed, err := s.seal(r)
	if err != nil {
		return err
	}
	version := uuid.NewString()
	result, err := s.DB.ExecContext(ctx, `UPDATE skill_tracking SET sealed=$1,active=$2,next_check=$3,version=$4
 WHERE id=$5 AND user_id=$6 AND sku=$7 AND version=$8`, sealed, r.State == "active", r.next, version, r.ID, r.owner, s.SKU, r.version)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	r.version = version
	return nil
}

var conflict = errors.New("too many or duplicate rules")

func (s *service) insert(ctx context.Context, r *rule) error {
	sealed, err := s.seal(r)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT username FROM users WHERE username=$1 FOR UPDATE", r.owner); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT sealed FROM skill_tracking WHERE sku=$1 AND user_id=$2", s.SKU, r.owner)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return err
		}
		plain, e := s.Box.Open(raw)
		var env envelope
		if e != nil || json.Unmarshal([]byte(plain), &env) != nil || env.Rule == nil {
			return errors.New("invalid rule")
		}
		old := env.Rule
		if count >= 30 || old.Kind == r.Kind && strings.EqualFold(old.Label, r.Label) && (r.Due == nil || old.Due != nil && r.Due.Equal(*old.Due)) {
			return conflict
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO skill_tracking(id,sku,user_id,next_check,sealed) VALUES($1,$2,$3,$4,$5)", r.ID, s.SKU, r.owner, r.next, sealed)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *service) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := req.Context()
	u := auth.GetUser(ctx)
	fail := func(code int, msg string) { httpx.WriteErr(w, code, msg) }
	if u == nil || u.Username == "" || auth.GetSessionID(ctx) == "" {
		fail(403, "请在本机控制台登录")
		return
	}
	user, now := u.Username, time.Now().UTC()
	if strings.HasSuffix(req.URL.Path, "/sources") {
		if !s.feed.limit.Allow() {
			fail(429, "查询频繁，请稍后再试")
			return
		}
		v, err := s.feed.get(ctx, now)
		if err != nil {
			fail(502, "公开来源暂不可用，请稍后重试或查看原站")
			return
		}
		httpx.WriteJSON(w, 200, v)
		return
	}
	if s.Box == nil {
		fail(503, "本机加密服务不可用")
		return
	}
	if req.Method == "GET" {
		rules, err := s.load(ctx, user, now)
		if err != nil {
			fail(503, "读取跟踪记录失败")
			return
		}
		var dest []imconnect.Destination
		enabled := s.Owned(ctx)
		if enabled && s.im != nil {
			dest, _ = s.im.Destinations(ctx, user)
		}
		httpx.WriteJSON(w, 200, map[string]any{"rules": rules, "enabled": enabled, "destinations": dest, "push": enabled && s.Push != nil && s.Push.HasSubscription(ctx, user)})
		return
	}
	var input struct {
		settings
		Action, ID string
		Consent    bool
	}
	if req.Header.Get("X-Skill-Tracking") != "1" || req.Header.Get("Sec-Fetch-Site") == "cross-site" {
		fail(403, "请在本机控制台操作")
		return
	}
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&input) != nil {
		fail(400, "请求格式错误")
		return
	}
	var err error
	switch input.Action {
	case "add", "resume":
		if !s.Owned(ctx) {
			fail(403, "此专业包尚未开放持续跟踪")
			return
		}
		if !input.Consent {
			fail(400, "请确认跟踪条件与通知范围")
			return
		}
		r := &rule{ID: uuid.NewString(), owner: user, State: "active", settings: input.settings}
		if input.Action == "resume" {
			r, err = s.find(ctx, user, input.ID)
			if err != nil || r.State != "paused" {
				fail(409, "请刷新跟踪状态")
				return
			}
			r.State = "active"
			r.Issue = ""
		}
		r.Label = strings.TrimSpace(r.Label)
		if r.Label == "" || utf8.RuneCountInString(r.Label) > 100 || strings.IndexFunc(r.Label, unicode.IsControl) >= 0 {
			fail(400, "请填写简短的关键词或事项")
			return
		}
		if r.Destination != "" {
			var targets []imconnect.Destination
			if s.im != nil {
				targets, _ = s.im.Destinations(ctx, user)
			}
			if !slices.ContainsFunc(targets, func(d imconnect.Destination) bool { return d.ID == r.Destination }) {
				fail(409, "请重新选择已绑定会话")
				return
			}
		}
		if r.Push && (s.Push == nil || !s.Push.HasSubscription(ctx, user)) {
			fail(409, "请先订阅浏览器通知")
			return
		}
		switch r.Kind {
		case "keyword":
			if r.Due != nil || r.Lead != 0 {
				fail(400, "关键词跟踪不能设置时间")
				return
			}
			data, e := s.feed.get(ctx, now)
			if e != nil {
				fail(502, "无法建立当前列表基线，稍后重试")
				return
			}
			r.record(now, data, true)
		case "deadline":
			if r.Due == nil || !r.Due.After(now) || r.Due.After(now.AddDate(10, 0, 0)) || !slices.Contains([]int{0, 60, 1440, 4320, 10080, 43200}, r.Lead) {
				fail(400, "请检查提醒时间，需在未来十年内")
				return
			}
			r.next = r.Due.UTC()
			if before := r.Due.Add(-time.Duration(r.Lead) * time.Minute); before.After(now) {
				r.next = before
			}
		default:
			fail(400, "未知跟踪条件")
			return
		}
		if input.Action == "add" {
			err = s.insert(ctx, r)
		} else {
			err = s.persist(ctx, r)
		}
	case "pause":
		r, e := s.find(ctx, user, input.ID)
		if e != nil || r.State != "active" {
			fail(409, "请刷新跟踪状态")
			return
		}
		r.State = "paused"
		err = s.persist(ctx, r)
	case "remove":
		_, err = s.DB.ExecContext(ctx, "DELETE FROM skill_tracking WHERE sku=$1 AND user_id=$2 AND id::text=$3", s.SKU, user, input.ID)
	default:
		fail(400, "未知操作")
		return
	}
	if errors.Is(err, conflict) {
		fail(409, "已有相同规则或已达 30 条，请检查跟踪列表")
		return
	}
	if err != nil {
		fail(409, "保存失败，请刷新后重试")
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func (s *service) find(ctx context.Context, user, id string) (*rule, error) {
	list, err := s.load(ctx, user, time.Now())
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (r *rule) record(now time.Time, data Result, baseline bool) bool {
	r.Checked = &now
	r.next = now.Add(30 * time.Minute)
	r.Issue = ""
	var added []notice
	for _, e := range data.Items {
		if r.Label != "*" && !strings.Contains(strings.ToLower(e.Title), strings.ToLower(r.Label)) {
			continue
		}
		digest := sha256.Sum256([]byte(e.URL + "\n" + e.Date + "\n" + e.Title))
		key := hex.EncodeToString(digest[:])
		if slices.Contains(r.seen, key) {
			continue
		}
		r.seen = append(r.seen, key)
		if !baseline {
			added = append(added, notice{now, "匹配到新条目", &e})
		}
	}
	if len(r.seen) > 160 {
		r.seen = r.seen[len(r.seen)-160:]
	}
	r.Notices = append(added, r.Notices...)
	r.Notices = r.Notices[:min(20, len(r.Notices))]
	return len(added) > 0
}

func (s *service) check(ctx context.Context, r *rule, now time.Time) bool {
	if r.Kind == "keyword" {
		data, err := s.feed.get(ctx, now)
		if err != nil {
			r.Issue = "公开来源暂不可用，稍后自动重试"
			r.next = now.Add(15 * time.Minute)
			return false
		}
		return r.record(now, data, false)
	}
	r.Checked = &now
	text := "已到提醒时间"
	if now.Before(*r.Due) {
		text = "提前提醒，约定时间为 " + r.Due.In(china).Format("2006-01-02 15:04") + "（北京时间）"
		r.next = r.Due.UTC()
	} else {
		r.State = "done"
		if now.Sub(*r.Due) > 2*time.Minute {
			text = "约定时间已过，补发提醒"
		}
	}
	r.Notices = append([]notice{{Time: now, Text: text}}, r.Notices...)
	return true
}

func (s *service) scan(ctx context.Context, now time.Time) error {
	if s.Box == nil || !s.Owned(ctx) {
		return nil
	}
	rules, err := s.load(ctx, "", now)
	if err != nil {
		return err
	}
	for _, r := range rules {
		notify := s.check(ctx, r, now)
		if notify {
			r.Delivery = ""
		}
		// Commit first. A competing worker or a pause/delete invalidates this check.
		if err = s.persist(ctx, r); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return err
		}
		if !notify || !s.Owned(ctx) {
			continue
		}
		if r.Destination != "" {
			send, cancel := context.WithTimeout(ctx, 10*time.Second)
			failed := s.im == nil || s.im.NotifyDestination(send, r.owner, r.Destination, "Roundpen · 技能跟踪有新提醒，请登录本机，在对应专业包的「我的跟踪」查看。") != nil
			cancel()
			if failed {
				r.Delivery = "会话通知未送达，请检查渠道与会话绑定"
				if e := s.persist(ctx, r); e != nil && !errors.Is(e, sql.ErrNoRows) {
					return e
				}
			}
		}
		if r.Push && s.Push != nil {
			push, cancel := context.WithTimeout(ctx, 8*time.Second)
			s.Push.Notify(push, r.owner, webpush.Payload{Type: "skill", Title: "Roundpen · 技能提醒", Body: "打开我的跟踪查看详情", URL: "/store/" + s.SKU})
			cancel()
		}
	}
	return nil
}
