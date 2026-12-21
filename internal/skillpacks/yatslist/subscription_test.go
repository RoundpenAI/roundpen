package yatslist

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func sample(now time.Time) snapshot {
	makeEvent := func(id, g string, days int) Event {
		e := Event{ID: id, Group: g, Title: "项目" + id, Start: "2027-02-05", Area: "线上", URL: "https://example.org/join", Link: "https://yatslist.com/e/" + id, Summary: "创新比赛", Prize: "奖项", Tags: []string{"设计"}}
		if days != 0 {
			e.Cutoff = now.AddDate(0, 0, days).Unix()
			e.Deadline = now.AddDate(0, 0, days).Format(time.RFC3339)
		}
		return e
	}
	local := makeEvent("sz", "sz", 0)
	local.Start = "2027-02-01"
	bad := makeEvent("bad", "sz", 0)
	bad.URL = "javascript:x"
	return snapshot{now, []Event{local, makeEvent("other", "bj", 0), makeEvent("soon", "hackathons", 3), makeEvent("ended", "hackathons", -1), makeEvent("missing", "hackathons", 0), makeEvent("future", "hackathons", 4), bad, local}}
}

func TestDigest(t *testing.T) {
	now := time.Date(2027, 2, 1, 9, 0, 0, 0, zone)
	d := sample(now)
	a := d.active(now)
	if len(a) != 3 || a[0].ID != "soon" || a[1].ID != "sz" || a[2].ID != "future" {
		t.Fatal(a)
	}
	r := &subscription{options: options{Groups: []string{"sz", "hackathons"}}}
	first := r.choose(a, now)
	text := digest(first)
	if len(first) != 2 || !strings.Contains(text, "报名截止") || !strings.Contains(text, "奖金") || !strings.Contains(text, attribution) || !strings.Contains(text, first[0].URL) || !strings.Contains(text, first[0].Link) {
		t.Fatal(text)
	}
	if digest(r.choose(a, now)) != "" {
		t.Fatal("not silent")
	}
	next := now.AddDate(0, 0, 1)
	if x := r.choose(d.active(next), next); len(x) != 1 || x[0].ID != "future" {
		t.Fatal(x)
	}
}

type inbox struct{ lines []string }

func (i *inbox) Destinations(context.Context, string) ([]imconnect.Destination, error) {
	return []imconnect.Destination{{ID: "chat"}}, nil
}
func (i *inbox) NotifyDestination(_ context.Context, u, id, text string) error {
	i.lines = append(i.lines, u+" "+id+" "+text)
	return nil
}
func TestDailySchedule(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("no test database")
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
	sessions := storage.NewSessionStore(db)
	a, b := uuid.NewString(), uuid.NewString()
	for _, u := range []string{a, b} {
		if _, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES ($1,$2)", u, "rp-"+u); err != nil {
			t.Fatal(err)
		}
		defer db.SQL.Exec("DELETE FROM users WHERE username=$1", u)
		if err = sessions.Create(ctx, storage.Session{ID: uuid.NewString(), UserID: u, TokenHash: auth.HashSessionToken(u), CreatedAt: time.Now(), LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	box, _ := secretbox.New(make([]byte, 32))
	im := &inbox{}
	owned := false
	s := &service{skillruntime.Host{SKU: sku, Owned: func(context.Context) bool { return owned }, Services: skillruntime.Services{DB: db.SQL, Box: box}}, im, newFeed()}
	handler := auth.Middleware(storage.NewUserStore(db), sessions)(s)
	call := func(user, body string, status int) subscription {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, path+"/subscription", strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: user})
		r.Header.Set("X-Skill-Tracking", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("status %d want %d", w.Code, status)
		}
		var data struct{ Subscription subscription }
		json.Unmarshal(w.Body.Bytes(), &data)
		return data.Subscription
	}
	add := `{"action":"save","groups":["sz","hackathons"],"destination":"chat","consent":true}`
	call(a, add, 403)
	owned = true
	call(a, strings.Replace(add, "true", "false", 1), 400)
	call(a, strings.Replace(add, "chat", "other", 1), 409)
	call(a, add, 200)
	if call(b, "", 200).Active || !call(a, "", 200).Active {
		t.Fatal("account isolation")
	}
	tm := nine(time.Now()).AddDate(0, 0, 1)
	check := func(at time.Time, n int) {
		t.Helper()
		if err := s.scan(ctx, at); err != nil {
			t.Fatal(err)
		}
		if len(im.lines) != n {
			t.Fatalf("deliveries %d want %d", len(im.lines), n)
		}
	}
	s.feed.cached = sample(tm)
	check(tm.Add(-time.Minute), 0)
	owned = false
	check(tm, 0)
	owned = true
	s.feed.cached.Synced = tm.Add(-time.Hour)
	s.feed.retry = tm.Add(30 * time.Minute)
	check(tm, 0)
	s.feed.cached.Synced = tm
	check(tm.Add(time.Minute), 1)
	check(tm.Add(5*time.Minute), 1)
	if !strings.HasPrefix(im.lines[0], a+" chat ") || len(call(a, "", 200).Batch) != 2 {
		t.Fatal("unexpected target or digest")
	}
	s.feed.cached.Synced = tm.AddDate(0, 0, 1)
	check(s.feed.cached.Synced, 2)
	s.feed.cached.Synced = tm.AddDate(0, 0, 2)
	check(s.feed.cached.Synced, 2)
	stale, _ := s.load(ctx, a)
	call(a, `{"action":"pause"}`, 200)
	if !errors.Is(s.save(ctx, stale, tm), sql.ErrNoRows) {
		t.Fatal("stale job")
	}
	call(a, `{"action":"remove"}`, 200)
	if call(a, "", 200).Groups != nil {
		t.Fatal("retained")
	}
}
