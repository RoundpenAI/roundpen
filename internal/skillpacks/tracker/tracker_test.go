package tracker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/webpush"
	"github.com/google/uuid"
)

type fake struct {
	texts  []string
	users  []string
	pushes []webpush.Payload
}

func (f *fake) Destinations(context.Context, string) ([]imconnect.Destination, error) {
	return []imconnect.Destination{{ID: "pinned"}}, nil
}
func (f *fake) NotifyDestination(_ context.Context, user, id, text string) error {
	f.users = append(f.users, user+"/"+id)
	f.texts = append(f.texts, text)
	return errors.New("session expired")
}
func (f *fake) HasSubscription(context.Context, string) bool          { return true }
func (f *fake) Notify(_ context.Context, u string, p webpush.Payload) { f.pushes = append(f.pushes, p) }

func TestTracking(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL")
	}
	ctx := t.Context()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := uuid.NewString(), uuid.NewString()
	sessions := storage.NewSessionStore(db)
	for _, u := range []string{a, b} {
		if _, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES($1,$2)", u, "rp-"+u); err != nil {
			t.Fatal(err)
		}
		defer db.SQL.Exec("DELETE FROM users WHERE username=$1", u)
		if err = sessions.Create(ctx, storage.Session{ID: uuid.NewString(), UserID: u, TokenHash: auth.HashSessionToken(u), CreatedAt: time.Now(), LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	box, _ := secretbox.New(make([]byte, 32))
	out := &fake{}
	owned := false
	s := &service{skillruntime.Host{SKU: "bid", Owned: func(context.Context) bool { return owned }, Services: skillruntime.Services{DB: db.SQL, Box: box, Push: out}}, out, newFeed("bid")}
	handler := auth.Middleware(storage.NewUserStore(db), sessions)(s)
	call := func(user, body string, expected int) []rule {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "/v1/me/skill-store/bid/tracking", strings.NewReader(body))
		if user == "" {
			r.Header.Set("X-API-Key", "rp-"+a)
		} else {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: user})
		}
		r.Header.Set("X-Skill-Tracking", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("status %d expected %d %s", w.Code, expected, w.Body)
		}
		var v struct{ Rules []rule }
		json.Unmarshal(w.Body.Bytes(), &v)
		return v.Rules
	}
	now := time.Now().UTC()
	data := Result{Fetched: now, Items: []Entry{{Title: "private-42 initial"}}}
	s.feed.cached = data
	add := `{"action":"add","kind":"keyword","label":"private-42","consent":true,"destination":"pinned","push":true}`
	call("", add, 403)
	call(a, add, 403)
	owned = true
	call(a, strings.Replace(add, "true", "false", 1), 400)
	call(a, strings.Replace(add, "pinned", "other", 1), 409)
	call(a, add, 200)
	call(a, add, 409)
	rules := call(a, "", 200)
	if len(rules) != 1 || len(rules[0].Notices) != 0 || len(call(b, "", 200)) > 0 {
		t.Fatal("initial state/isolation")
	}
	var ciphertext string
	if err = db.SQL.QueryRow("select sealed from skill_tracking where user_id=$1", a).Scan(&ciphertext); err != nil || strings.Contains(ciphertext, "private") || !secretbox.IsSealed(ciphertext) {
		t.Fatal("plaintext")
	}
	id := rules[0].ID
	other := *s
	other.SKU = "insurance"
	if x, e := other.load(ctx, a, now); e != nil || len(x) > 0 {
		t.Fatal("cross-pack")
	}
	pause := `{"action":"pause","id":"` + id + `"}`
	call(b, pause, 409)
	scan := func(minutes int) {
		t.Helper()
		tm := now.Add(time.Duration(minutes) * time.Minute)
		s.feed.cached.Fetched = tm
		if e := s.scan(ctx, tm); e != nil {
			t.Fatal(e)
		}
	}
	s.feed.cached.Items = append(s.feed.cached.Items, Entry{Title: "private-42 correction"}, Entry{Title: "other"})
	owned = false
	scan(31)
	if len(out.users) != 0 {
		t.Fatal("unauthorized delivery")
	}
	owned = true
	scan(32)
	scan(32)
	scan(64)
	rules = call(a, "", 200)
	if len(out.texts) != 1 || len(out.pushes) != 1 || out.users[0] != a+"/pinned" || strings.Contains(out.texts[0], "private") || strings.Contains(out.pushes[0].Body, "private") || len(rules[0].Notices) != 1 || rules[0].Delivery == "" {
		t.Fatal("delivery, privacy or deduplication")
	}
	stale, _ := s.find(ctx, a, id)
	call(a, pause, 200)
	if !errors.Is(s.persist(ctx, stale), sql.ErrNoRows) {
		t.Fatal("stale check")
	}
	scan(96)
	s.feed.cached.Items = append(s.feed.cached.Items, Entry{Title: "private-42 paused"})
	call(a, `{"action":"resume","consent":true,"id":"`+id+`"}`, 200)
	scan(128)
	if len(out.users) != 1 {
		t.Fatal("retroactive alert")
	}
	call(a, strings.Replace(pause, "pause", "remove", 1), 200)
	if len(call(a, "", 200)) != 0 {
		t.Fatal("remove")
	}
	due := now.Add(3 * time.Hour)
	deadline := `{"action":"add","kind":"deadline","label":"followup","consent":true,"due":"` + due.Format(time.RFC3339) + `","lead":60,"push":true}`
	call(b, deadline, 200)
	scan(119)
	if len(out.pushes) != 1 {
		t.Fatal("early")
	}
	scan(120)
	scan(121)
	if len(out.pushes) != 2 {
		t.Fatal("advance")
	}
	scan(300)
	scan(301)
	rules = call(b, "", 200)
	if len(rules) != 1 || len(rules[0].Notices) != 2 || rules[0].State != "done" || len(out.pushes) != 3 {
		t.Fatal("missed offline deadline")
	}
	call(a, deadline, 200)
	scan(400)
	if len(call(a, "", 200)[0].Notices) != 1 {
		t.Fatal("duplicate offline catchup")
	}
}

func TestSourceParsers(t *testing.T) {
	cases := map[string]string{
		"bid":       `<dd rdate="2026-12-01"><a href="/cgxxhw/x" title="设备"><span>[X]</span></a></dd>`,
		"office":    `<li><a class="pc_1600" href="./report">报告</a><span>2026-12-01</span></li>`,
		"insurance": `<record><![CDATA[<div class="xhyw-con"><div class="xhyw-title"><a href="/abc">协会要闻</a></div><div class="xhyw-detail"><span>2026-12-01</span></div></div>]]></record>`,
		"sales":     `<table><tr><td><div class="exhibit-name">科技</div></td><td>2026-12-01 - 2026-12-07</td></tr></table>`,
		"video":     `<rss><channel><item><title>视频</title><link>https://www.ithome.com/a</link><pubDate>Tue, 01 Dec 2026 08:00:00 GMT</pubDate></item></channel></rss>`,
	}
	for k, body := range cases {
		got := parse(k, []byte(body))
		if len(got) != 1 || !strings.HasPrefix(got[0].Date, "2026-12-01") || !strings.HasPrefix(got[0].URL, "https://") {
			t.Fatal(k, got)
		}
	}
	if len(parse("video", []byte(strings.Replace(cases["video"], "www.ithome.com", "not-trusted.invalid", 1)))) != 0 {
		t.Fatal("unsafe article link")
	}
}

func TestScanFailureKeepsBaseline(t *testing.T) {
	f := newFeed("video")
	now := time.Now()
	f.retry = now.Add(time.Hour)
	s := &service{feed: f}
	r := &rule{settings: settings{Kind: "keyword", Label: "*"}}
	r.record(now, Result{Items: []Entry{{Title: "old"}}}, true)
	if s.check(t.Context(), r, now) || len(r.seen) != 1 || r.Issue == "" {
		t.Fatal(r)
	}
}
