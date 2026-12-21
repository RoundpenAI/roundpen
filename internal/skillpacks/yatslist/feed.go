// Package yatslist reads the shared Skill Hub snapshot. NAS installations
// never poll the original collections or forward personal preferences.
package yatslist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

const sku = "yatslist"
const path = "/v1/me/skill-store/" + sku
const attribution = "数据来源 Yat's List（yatslist.com）"

var zone = func() *time.Location {
	l, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return l
}()

func nine(now time.Time) time.Time {
	t := now.In(zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, zone)
}

type Event struct {
	ID       string   `json:"id"`
	Group    string   `json:"group"`
	Title    string   `json:"title"`
	Start    string   `json:"start,omitempty"`
	End      string   `json:"end,omitempty"`
	Area     string   `json:"area"`
	Summary  string   `json:"summary,omitempty"`
	Tags     []string `json:"categories,omitempty"`
	Deadline string   `json:"deadline,omitempty"`
	Cutoff   int64    `json:"cutoff,omitempty"`
	Expires  int64    `json:"expires,omitempty"`
	Prize    string   `json:"prize,omitempty"`
	URL      string   `json:"url"`
	Link     string   `json:"link"`
}
type snapshot struct {
	Synced time.Time `json:"synced"`
	Events []Event   `json:"events"`
}
type feed struct {
	mu       sync.Mutex
	endpoint string
	client   *http.Client
	cached   snapshot
	retry    time.Time
}

func newFeed() *feed {
	base := strings.TrimRight(os.Getenv("ROUNDPEN_SKILL_HUB_URL"), "/")
	if base == "" {
		base = "https://skill.ttz.ac.cn"
	}
	return &feed{endpoint: base + "/v1/yatslist", client: &http.Client{Timeout: 18 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func safe(s string, detail bool) bool {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s, "\r\n\t \\") {
		return false
	}
	if detail {
		return u.Scheme == "https" && u.Host == "yatslist.com"
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

var notReady = errors.New("activity snapshot not ready")

func (f *feed) read(ctx context.Context, now time.Time) (snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	latest := nine(now)
	if now.Before(latest) {
		latest = latest.AddDate(0, 0, -1)
	}
	if !f.cached.Synced.Before(latest) {
		return f.cached, nil
	}
	if now.Before(f.retry) {
		if f.cached.Events != nil {
			return f.cached, nil
		}
		return snapshot{}, notReady
	}
	f.retry = now.Add(time.Minute)
	req, err := http.NewRequestWithContext(ctx, "GET", f.endpoint, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return snapshot{}, notReady
	}
	res, err := f.client.Do(req)
	if err != nil {
		return snapshot{}, notReady
	}
	defer res.Body.Close()
	var data snapshot
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 12<<20)).Decode(&data) != nil || data.Synced.IsZero() || data.Events == nil || data.Synced.After(now.Add(2*time.Minute)) {
		return snapshot{}, notReady
	}
	f.cached = data
	return data, nil
}
func (d snapshot) active(now time.Time) []Event {
	out := make([]Event, 0, len(d.Events))
	ids := map[string]bool{}
	for _, e := range d.Events {
		if e.ID == "" || ids[e.ID] || e.Title == "" || !safe(e.Link, true) || !safe(e.URL, false) {
			continue
		}
		if e.Group != "hk" && e.Group != "sz" && e.Group != "hackathons" {
			continue
		}
		if e.Group == "hackathons" && (e.Cutoff <= 0 || e.Deadline == "") {
			continue
		}
		if e.Expires != 0 && e.Expires <= now.Unix() || e.Cutoff != 0 && e.Cutoff <= now.Unix() {
			continue
		}
		ids[e.ID] = true
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b Event) int {
		if a.soon(now) != b.soon(now) {
			if a.soon(now) {
				return -1
			}
			return 1
		}
		x, y := a.Start, b.Start
		if x == "" {
			x = "~"
		}
		if y == "" {
			y = "~"
		}
		return strings.Compare(x, y)
	})
	return out
}
func (e Event) soon(now time.Time) bool {
	return e.Cutoff > now.Unix() && e.Cutoff <= now.Add(72*time.Hour).Unix()
}
func display(s string) string {
	if s == "" {
		return "时间待定"
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(zone).Format("2006-01-02 15:04")
	}
	return s + "（时刻未提供）"
}
func (e Event) line() string {
	parts := []string{display(e.Start), e.Title}
	if e.Area != "" {
		parts = append(parts, e.Area)
	}
	if e.Summary != "" {
		parts = append(parts, e.Summary)
	}
	if len(e.Tags) > 0 && (e.Summary == "" || e.Group == "hackathons" && len([]rune(e.Summary)) <= 10) {
		parts = append(parts, strings.Join(e.Tags, "、"))
	}
	if e.Deadline != "" {
		parts = append(parts, "报名截止 "+display(e.Deadline))
	}
	if e.Prize != "" {
		parts = append(parts, "奖金 "+e.Prize)
	}
	parts = append(parts, "详情 "+e.Link, "报名 "+e.URL)
	return strings.Join(parts, " · ")
}
func digest(rows []Event) string {
	if len(rows) == 0 {
		return ""
	}
	head := fmt.Sprintf("活动雷达 · %d 场（北京时间）\n%s", len(rows), attribution)
	for i, e := range rows {
		line := e.line()
		if i == 3 || len(head)+len(line) > 2700 {
			head += "\n完整清单请在 Roundpen 的活动雷达中查看。"
			break
		}
		head += "\n" + line
	}
	return head
}
