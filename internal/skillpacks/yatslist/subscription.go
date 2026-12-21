package yatslist

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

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

func Module() skillruntime.Module {
	return skillruntime.Module{SKU: sku, Setup: func(h skillruntime.Host) skillruntime.Extension {
		s := &service{h, h.IM, newFeed()}
		h.Mux.Handle("GET "+path+"/events", s)
		h.Mux.Handle("GET "+path+"/subscription", s)
		h.Mux.Handle("POST "+path+"/subscription", s)
		return skillruntime.Extension{Panel: sku, Jobs: []skillruntime.Job{{Name: "daily", Every: time.Minute, Check: s.scan}}}
	}}
}

type options struct {
	Groups      []string `json:"groups"`
	Destination string   `json:"destination,omitempty"`
	Push        bool     `json:"push"`
}
type subscription struct {
	options
	Active         bool       `json:"active"`
	Checked        *time.Time `json:"checked,omitempty"`
	Sent           *time.Time `json:"sent,omitempty"`
	Batch          []string   `json:"batch,omitempty"`
	Issue          string     `json:"issue,omitempty"`
	owner, version string
	seen           map[string]int64
}
type stored struct {
	Owner string
	Sub   *subscription
	Seen  map[string]int64
}

func (s *service) load(ctx context.Context, user string) (*subscription, error) {
	var raw, version string
	err := s.DB.QueryRowContext(ctx, "SELECT sealed,version FROM skill_tracking WHERE sku=$1 AND user_id=$2", sku, user).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return &subscription{owner: user}, nil
	}
	if err != nil {
		return nil, err
	}
	text, err := s.Box.Open(raw)
	var st stored
	if err != nil || !secretbox.IsSealed(raw) || json.Unmarshal([]byte(text), &st) != nil || st.Owner != user || st.Sub == nil {
		return nil, errors.New("invalid subscription")
	}
	st.Sub.owner, st.Sub.version, st.Sub.seen = user, version, st.Seen
	return st.Sub, nil
}
func (s *service) save(ctx context.Context, r *subscription, next time.Time) error {
	data, err := json.Marshal(stored{r.owner, r, r.seen})
	if err != nil {
		return err
	}
	sealed, err := s.Box.Seal(string(data))
	if err != nil {
		return err
	}
	version := uuid.NewString()
	var res sql.Result
	if r.version == "" {
		res, err = s.DB.ExecContext(ctx, "INSERT INTO skill_tracking(sku,user_id,active,next_check,sealed,version) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING", sku, r.owner, r.Active, next, sealed, version)
	} else {
		res, err = s.DB.ExecContext(ctx, "UPDATE skill_tracking SET active=$3,next_check=$4,sealed=$5,version=$6 WHERE sku=$1 AND user_id=$2 AND version=$7", sku, r.owner, r.Active, next, sealed, version, r.version)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	r.version = version
	return nil
}
func (s *service) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := req.Context()
	u := auth.GetUser(ctx)
	if u == nil || u.Username == "" || auth.GetSessionID(ctx) == "" {
		httpx.WriteErr(w, 403, "请登录 Roundpen")
		return
	}
	user, now := u.Username, time.Now()
	if strings.HasSuffix(req.URL.Path, "/events") {
		d, err := s.feed.read(ctx, now)
		if err != nil {
			httpx.WriteErr(w, 503, "活动清单暂不可用，请稍后重试")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"synced": d.Synced, "events": d.active(now), "attribution": attribution, "now": now})
		return
	}
	if s.Box == nil {
		httpx.WriteErr(w, 503, "加密服务不可用")
		return
	}
	sub, err := s.load(ctx, user)
	if err != nil {
		httpx.WriteErr(w, 503, "读取订阅失败")
		return
	}
	owned := s.Owned(ctx)
	var dest []imconnect.Destination
	if owned && s.im != nil {
		dest, _ = s.im.Destinations(ctx, user)
	}
	canPush := owned && s.Push != nil && s.Push.HasSubscription(ctx, user)
	if req.Method == "GET" {
		httpx.WriteJSON(w, 200, map[string]any{"subscription": sub, "enabled": owned, "destinations": dest, "push": canPush})
		return
	}
	var input struct {
		options
		Action  string
		Consent bool
	}
	if req.Header.Get("X-Skill-Tracking") != "1" || req.Header.Get("Sec-Fetch-Site") == "cross-site" {
		httpx.WriteErr(w, 403, "请在本机操作")
		return
	}
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&input) != nil {
		httpx.WriteErr(w, 400, "请求格式错误")
		return
	}
	next := nine(now)
	if !now.Before(next) {
		next = next.AddDate(0, 0, 1)
	}
	switch input.Action {
	case "save":
		if !owned {
			httpx.WriteErr(w, 403, "每日提醒需先解锁")
			return
		}
		if !input.Consent || len(input.Groups) == 0 || len(input.Groups) > 3 {
			httpx.WriteErr(w, 400, "请选择范围并确认订阅")
			return
		}
		for _, g := range input.Groups {
			if g != "hk" && g != "sz" && g != "hackathons" {
				httpx.WriteErr(w, 400, "不支持的清单")
				return
			}
		}
		if input.Push && !canPush || input.Destination != "" && !slices.ContainsFunc(dest, func(d imconnect.Destination) bool { return d.ID == input.Destination }) {
			httpx.WriteErr(w, 409, "通知目标不可用，请重新选择")
			return
		}
		sub.Active = true
		sub.options = input.options
		sub.Issue = ""
		err = s.save(ctx, sub, next)
	case "pause":
		if sub.version == "" {
			httpx.WriteErr(w, 404, "暂无订阅")
			return
		}
		sub.Active = false
		err = s.save(ctx, sub, next)
	case "remove":
		_, err = s.DB.ExecContext(ctx, "DELETE FROM skill_tracking WHERE sku=$1 AND user_id=$2", sku, user)
	default:
		httpx.WriteErr(w, 400, "无效操作")
		return
	}
	if err != nil {
		httpx.WriteErr(w, 409, "状态已变化，请刷新后重试")
		return
	}
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

// Dated signups enter the digest once inside their last 72 hours.
// Listings without a cutoff enter on first discovery. A silent check
// preserves the previous non-empty digest and never sends a placeholder.
func (r *subscription) choose(rows []Event, now time.Time) []Event {
	if r.seen == nil {
		r.seen = map[string]int64{}
	}
	for id, until := range r.seen {
		if until < now.Unix() {
			delete(r.seen, id)
		}
	}
	var picked []Event
	var ids []string
	for _, e := range rows {
		if r.seen[e.ID] != 0 {
			// Keep a still-listed entry deduplicated even when the source has no end date.
			r.seen[e.ID] = max(r.seen[e.ID], now.AddDate(0, 3, 0).Unix())
			continue
		}
		if !slices.Contains(r.Groups, e.Group) || e.Cutoff > 0 && !e.soon(now) {
			continue
		}
		r.seen[e.ID] = max(e.Expires, now.AddDate(0, 3, 0).Unix())
		ids = append(ids, e.ID)
		picked = append(picked, e)
	}
	r.Checked = &now
	if len(picked) > 0 {
		r.Batch = ids
		r.Sent = &now
		r.Issue = ""
	}
	return picked
}
func (s *service) scan(ctx context.Context, now time.Time) error {
	due := nine(now)
	if now.Before(due) || s.Box == nil || !s.Owned(ctx) {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT user_id,version FROM skill_tracking WHERE sku=$1 AND active AND next_check<=$2 ORDER BY next_check LIMIT 100", sku, now)
	if err != nil {
		return err
	}
	users := map[string]string{}
	for rows.Next() {
		var user, version string
		if err = rows.Scan(&user, &version); err != nil {
			rows.Close()
			return err
		}
		users[user] = version
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(users) == 0 {
		return err
	}
	data, err := s.feed.read(ctx, now)
	if err != nil {
		return err
	}
	if data.Synced.Before(due) {
		return nil
	}
	active := data.active(now)
	for user, version := range users {
		sub, err := s.load(ctx, user)
		if err != nil || !sub.Active || sub.version != version {
			continue
		}
		picked := sub.choose(active, now)
		// Reserve today's delivery before external I/O, also invalidating stale jobs.
		if err = s.save(ctx, sub, due.AddDate(0, 0, 1)); errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return err
		}
		if len(picked) == 0 || !s.Owned(ctx) {
			continue
		}
		if sub.Destination != "" {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			failed := s.im == nil || s.im.NotifyDestination(c, user, sub.Destination, digest(picked)) != nil
			cancel()
			if failed {
				sub.Issue = "会话投递失败，请重新确认接收会话"
				if err = s.save(ctx, sub, due.AddDate(0, 0, 1)); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
		}
		if sub.Push && s.Push != nil {
			c, cancel := context.WithTimeout(ctx, 8*time.Second)
			s.Push.Notify(c, user, webpush.Payload{Type: "skill", Title: "Yat’s List · 今日活动", Body: fmt.Sprintf("%d 场活动符合条件，点击查看报名时间和链接。", len(picked)), URL: "/store/" + sku})
			cancel()
		}
	}
	return nil
}
