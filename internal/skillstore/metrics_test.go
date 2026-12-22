package skillstore

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestMetricPipeline(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated test database")
	}
	ctx := t.Context()
	db, err := storage.OpenPostgres(ctx, dsn)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	defer db.Close()
	check(db.MigrateEmbedded(ctx))
	user := uuid.NewString()
	session := uuid.NewString()
	sessions := storage.NewSessionStore(db)
	_, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES($1,$2)", user, "rp-"+user)
	check(err)
	defer db.SQL.Exec("DELETE FROM users WHERE username=$1", user)
	check(sessions.Create(ctx, storage.Session{ID: uuid.NewString(), UserID: user, TokenHash: auth.HashSessionToken(user), CreatedAt: time.Now(), LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}))
	var first, product []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key, _ := hex.DecodeString(r.Header.Get("X-Metrics-Key"))
		sig, _ := hex.DecodeString(r.Header.Get("X-Metrics-Signature"))
		if r.URL.Path == "/v1/product-metrics" {
			if !ed25519.Verify(key, append([]byte("roundpen/product-metrics/v1\n"), raw...), sig) {
				t.Error("bad product signature")
			}
			product = raw
			w.WriteHeader(204)
			return
		}
		if r.URL.Path != "/v1/metrics" || !ed25519.Verify(key, append([]byte("roundpen/skill-metrics/v1\n"), raw...), sig) {
			t.Error("invalid signature")
		}
		if first == nil {
			first = raw
			w.WriteHeader(503)
			return
		}
		if !bytes.Equal(first, raw) {
			t.Error("retry changed")
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	t.Setenv("ROUNDPEN_SKILL_ANALYTICS", "true")
	remote := &hub{base: srv.URL, client: srv.Client(), last: collection{version: 2, items: catalog}, next: time.Now().Add(time.Hour)}
	m, err := newMetrics(ctx, db.SQL, remote)
	check(err)
	h := &Handler{db: db.SQL, metrics: m, hub: remote}
	mux := http.NewServeMux()
	h.mount(mux)
	handler := auth.Middleware(storage.NewUserStore(db), sessions)(mux)
	call := func(path, body string, code int) []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/me/"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: user})
		req.Header.Set("X-Skill-Metrics", "1")
		req.Header.Set("X-Product-Metrics", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s status %d want %d", path, w.Code, code)
		}
		return w.Body.Bytes()
	}
	call("skill-metrics", `{"kind":"paid","sku":"event"}`, 400)
	call("skill-metrics", `{"kind":"view","sku":"event","prompt":"no"}`, 400)
	call("skill-metrics", `{"kind":"view","sku":"event"}`, 204)
	call("skill-metrics", `{"kind":"click","sku":"event","index":0}`, 204)
	var draft struct{ Ticket, Template, AssistantID string }
	check(json.Unmarshal(call("skill-store/event/draft/0", "", 200), &draft))
	_, err = db.SQL.Exec("INSERT INTO agent_sessions(id,user_id,assistant_id,title) VALUES($1,$2,$3,'private-message')", session, user, draft.AssistantID)
	check(err)
	body, _ := json.Marshal(map[string]string{"sku": "event", "kind": "attach", "session": session, "template": draft.Template, "ticket": draft.Ticket})
	call("skill-metrics", string(body), 204)
	_, err = db.SQL.Exec(`INSERT INTO agent_runs(id,session_id,ordinal,status,finished_at)
 VALUES($1,$2,1,'finished',now()),($3,$2,2,'failed',now())`, uuid.NewString(), session, uuid.NewString())
	check(err)
	check(m.collect(ctx))
	check(m.collect(ctx))
	order := receipt{SKU: "stock", Number: "private-order", State: "pending"}
	admin := auth.WithUser(ctx, &storage.User{Username: user})
	m.payment(admin, "checkout", order)
	m.payment(admin, "checkout", order)
	order.State = "paid"
	m.payment(ctx, "status", order)
	m.payment(ctx, "status", order)
	if m.flush(ctx) == nil {
		t.Fatal("unexpected delivery")
	}
	check(m.flush(ctx))
	for _, secret := range []string{user, session, draft.Ticket, "private-message", "private-order", draft.AssistantID, find("event").Skills[0].Title} {
		if bytes.Contains(first, []byte(secret)) {
			t.Fatal("private data in batch")
		}
	}
	var batch []metricEvent
	check(json.Unmarshal(first, &batch))
	counts := map[string]int{}
	for _, e := range batch {
		counts[e.Kind]++
		if (e.Kind == "run" || e.Kind == "finished") && e.Template != draft.Template {
			t.Fatal("missing attribution")
		}
	}
	if len(batch) != 8 || counts["run"] != 2 || counts["finished"] != 1 || counts["checkout"] != 1 || counts["paid"] != 1 {
		t.Fatal(counts)
	}
	call("product-metrics", `{"module":"chat","path":"private"}`, 400)
	call("product-metrics", `{"module":"unknown"}`, 400)
	call("product-metrics", `{"module":"history"}`, 204)
	other, run := uuid.NewString(), uuid.NewString()
	_, err = db.SQL.Exec("INSERT INTO agent_sessions(id,user_id,title) VALUES($1,$2,'private-chat')", other, user)
	check(err)
	_, err = db.SQL.Exec("INSERT INTO agent_runs(id,session_id,ordinal,status,finished_at) VALUES($1,$2,1,'review',now())", run, other)
	check(err)
	_, err = db.SQL.Exec(`INSERT INTO agent_messages(id,session_id,run_id,role,content,meta) VALUES($1,$2,$1,'user','private-data','{}'),($3,$2,$1,'user','secret-turn','{"type":"follow_up"}')`, run, other, uuid.NewString())
	check(err)
	_, err = db.SQL.Exec("INSERT INTO agent_sessions(id,user_id,kind,title) VALUES($1,$2,'worker','private-worker')", uuid.NewString(), user)
	check(err)
	check(m.collectProduct(ctx))
	check(m.collectProduct(ctx))
	check(m.send(ctx, true))
	for _, secret := range []string{user, other, session, run, "private-", "secret-turn", draft.AssistantID} {
		if bytes.Contains(product, []byte(secret)) {
			t.Fatal("private data in product batch")
		}
	}
	var usage []metricEvent
	check(json.Unmarshal(product, &usage))
	byModule := map[string]int{}
	for _, e := range usage {
		if e.SKU != "" || e.Template != "" || e.Actor == "" {
			t.Fatal("unexpected product payload")
		}
		byModule[e.Module+"/"+e.Kind]++
	}
	for k, n := range map[string]int{"history/visit": 1, "skills/run": 2, "skills/finished": 1, "skills/failed": 1, "chat/run": 1, "chat/review": 1, "chat/followup": 1, "workers/worker": 1} {
		if byModule[k] != n {
			t.Fatalf("missing %s: %v", k, byModule)
		}
	}
	call("skill-metrics", `{"kind":"tool","sku":"event"}`, 204)
	call("skill-metrics", `{"enabled":false}`, 204)
	call("skill-metrics", `{"kind":"view","sku":"event"}`, 204)
	check(m.collect(ctx))
	call("product-metrics", `{"module":"workspace"}`, 204)
	check(m.collectProduct(ctx))
	var pending int
	check(db.SQL.QueryRow("SELECT count(*) FROM skill_metrics_outbox WHERE user_id=$1", user).Scan(&pending))
	if pending != 0 || m.enabled(ctx, user) {
		t.Fatal("opt-out not respected")
	}
}
