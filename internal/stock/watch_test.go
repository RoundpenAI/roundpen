package stock

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func sampleQuote(tm time.Time, price, move float64) *Quote {
	ma := 100.0
	return &Quote{Time: tm.Format(time.DateTime), Currency: "CNY", Price: price, Day: &move, MA20: &ma, History: []Point{{Date: tm.Format(time.DateOnly), Close: price}}}
}
func TestThresholds(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, cst)
	w := Watch{Config: Config{Symbol: "sh600519", Rules: Rules{Above: 101, Below: 98, Move: 3, MA: "both", Daily: true, Filings: true}}}
	if q, f := w.due(now); !q || f {
		t.Fatal("market hours")
	}
	if q, _ := w.due(now.Add(2 * time.Hour)); q {
		t.Fatal("lunch")
	}
	if q, f := w.due(now.AddDate(0, 0, -1)); q || f {
		t.Fatal("weekend")
	}
	if w.observe(now, true, false, sampleQuote(now, 99, 0), nil) {
		t.Fatal("initial")
	}
	now = now.Add(5 * time.Minute)
	if !w.observe(now, true, false, sampleQuote(now, 101, 3), nil) || len(w.Notices) != 1 || len(w.Sent) != 3 {
		t.Fatal(w)
	}
	now = now.Add(5 * time.Minute)
	if !w.observe(now, true, false, sampleQuote(now, 97, -4), nil) || len(w.Sent) != 6 {
		t.Fatal(w)
	}
	now = now.Add(5 * time.Minute)
	if w.observe(now, true, false, sampleQuote(now, 102, 5), nil) {
		t.Fatal("duplicate")
	}
	now = now.Add(5 * time.Minute)
	if w.observe(now, true, false, sampleQuote(now.Add(-time.Hour), 75, -9), nil) || w.Issue == "" || w.Last.Price != 102 {
		t.Fatal("stale")
	}
	now = time.Date(2026, 12, 21, 15, 15, 0, 0, cst)
	if q, f := w.due(now); !q || !f {
		t.Fatal("close")
	}
	w.Period = "2026-03-31"
	if !w.observe(now, true, true, sampleQuote(now.Add(-15*time.Minute), 102, 5), &Finance{End: "2026-06-30"}) || !strings.Contains(w.Notices[0].Text, "财报更新") || !strings.Contains(w.Notices[0].Text, "收盘复盘") {
		t.Fatal(w)
	}
	if q, f := w.due(now); q || f {
		t.Fatal("repeated closing checks")
	}
	w.Symbol = "usAAPL.OQ"
	for _, month := range []time.Month{1, 7} {
		now = time.Date(2026, month, 6, 14, 40, 0, 0, time.UTC)
		if q, _ := w.due(now); !q {
			t.Fatal("US open", month)
		}
	}
}

type quoteTransport struct{ n int }

func (q *quoteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q.n++
	tick := make([]string, 33)
	tick[2], tick[3], tick[4], tick[30] = "600519", "107", "100", "20261221100500"
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{"sh600519": map[string]any{"qt": map[string]any{"sh600519": tick}}}})
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}

type testMessenger struct{ user, dest, text string }

func (m *testMessenger) Destinations(context.Context, string) ([]imconnect.Destination, error) {
	return []imconnect.Destination{{ID: "one", Label: "fake"}}, nil
}
func (m *testMessenger) NotifyDestination(_ context.Context, user, dest, text string) error {
	m.user, m.dest, m.text = user, dest, text
	return nil
}

func TestUserWatches(t *testing.T) {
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
	for _, u := range []string{a, b} {
		if _, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES ($1,$2)", u, "rp-"+u); err != nil {
			t.Fatal(err)
		}
		defer db.SQL.Exec("DELETE FROM users WHERE username=$1", u)
	}
	owned := false
	im := &testMessenger{}
	m := Monitor{DB: db.SQL, Source: New(), Owned: func(context.Context) bool { return owned }, IM: im}
	ts := time.Date(2026, 12, 21, 10, 0, 0, 0, cst)
	tr := &quoteTransport{}
	m.Source.client.Transport = tr
	now := time.Now()
	m.Source.cached[a+"\x00600519"] = &Report{Security: Security{Code: "600519", symbol: "sh600519"}, Quote: sampleQuote(ts, 100, 0), Fetched: now}
	call := func(user, body string, code int) []Watch {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, watchPath, strings.NewReader(body))
		if user != "" {
			r = r.WithContext(auth.WithUser(ctx, &storage.User{Username: user}))
		}
		w := httptest.NewRecorder()
		m.serve(w, r)
		if w.Code != code {
			t.Fatalf("expected %d got %d %s", code, w.Code, w.Body)
		}
		var out struct{ Items []Watch }
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Items
	}
	body := `{"action":"save","code":"600519","above":105,"reason":"private","destination":"one","consent":true}`
	call("", body, 401)
	call(a, body, 403)
	owned = true
	call(a, strings.Replace(body, "true", "false", 1), 400)
	call(a, strings.Replace(body, "one", "other", 1), 409)
	call(a, body, 200)
	call(b, body, 409)
	call(a, body, 200)
	if len(call(a, "", 200)) != 1 || len(call(b, "", 200)) != 0 {
		t.Fatal("user isolation")
	}
	list, err := m.load(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.scan(ctx, ts.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if tr.n != 1 || len(call(a, "", 200)[0].Notices) != 1 || im.dest != "one" || im.user != a || strings.Contains(im.text, "600519") || strings.Contains(im.text, "private") {
		t.Fatal(err, im)
	}
	im.dest = ""
	if err = m.scan(ctx, ts.Add(6*time.Minute)); err != nil || im.dest != "" || len(call(a, "", 200)[0].Notices) != 1 {
		t.Fatal("duplicate", err)
	}
	list, _ = m.load(ctx, a)
	call(a, `{"action":"pause","code":"600519"}`, 200)
	if err = m.persist(ctx, &list[0], true); err != nil || im.dest != "" {
		t.Fatal("stale job")
	}
	owned = false
	call(a, `{"action":"resume","code":"600519"}`, 403)
	owned = true
	call(a, `{"action":"resume","code":"600519"}`, 200)
	if call(a, "", 200)[0].Last != nil {
		t.Fatal("resume baseline")
	}
	owned = false
	if err = m.scan(ctx, ts.Add(15*time.Minute)); err != nil || tr.n != 2 {
		t.Fatal(err)
	}
	// A provider change must invalidate the old baseline atomically
	// without affecting another member's watches.
	module := Module()
	ext := module.Setup(skillruntime.Host{SKU: module.SKU, Services: skillruntime.Services{DB: db.SQL}, Mux: http.NewServeMux()})
	m.Source.key = ext.Credentials[0]
	old := m.Source.cached[a+"\x00600519"]
	if err = m.save(ctx, b, old, Rules{Above: 110}); err != nil {
		t.Fatal(err)
	}
	tx, err := db.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = m.Source.key.OnChange(ctx, tx, a); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	other, err := m.load(ctx, b)
	if err != nil || len(other) != 1 || other[0].Paused {
		t.Fatal("other account affected", err)
	}
	list, err = m.load(ctx, a)
	if err != nil || len(list) != 1 || !list[0].Paused || list[0].Issue != changedFeed {
		t.Fatal("missing pause", err)
	}
	stale := *old
	stale.revision = uuid.NewString()
	if err = m.save(ctx, a, &stale, Rules{Above: 120}); err != errFeed {
		t.Fatal("accepted stale credential", err)
	}
	m.Source.key = nil
	call(a, `{"action":"remove","code":"600519"}`, 200)
	if len(call(a, "", 200)) != 0 {
		t.Fatal("retained")
	}
}
