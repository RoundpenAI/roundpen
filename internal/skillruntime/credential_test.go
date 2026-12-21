package skillruntime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestCredentialLifecycle(t *testing.T) {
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
	user := uuid.NewString()
	if _, err = db.SQL.Exec("INSERT INTO users(username,api_key) VALUES ($1,$2)", user, "rp-"+user); err != nil {
		t.Fatal(err)
	}
	defer db.SQL.Exec("DELETE FROM users WHERE username=$1", user)
	sessions := storage.NewSessionStore(db)
	if err = sessions.Create(ctx, storage.Session{ID: uuid.NewString(), UserID: user, TokenHash: auth.HashSessionToken(user), ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(), LastSeenAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	box, _ := secretbox.New(make([]byte, 32))
	host := Host{SKU: "demo", Services: Services{DB: db.SQL, Box: box}}
	key := host.Credential(Credential{ID: "service", Verify: func(_ context.Context, k string) error {
		if k == "test-valid" || k == "test-second" {
			return nil
		}
		return errors.New(k)
	}})
	handler := auth.Middleware(storage.NewUserStore(db), sessions)(key)
	call := func(method, value string, status int, session, header bool) string {
		t.Helper()
		r := httptest.NewRequest(method, "/v1/me/skill-store/demo/credentials/service", strings.NewReader(`{"key":"`+value+`"}`))
		if session {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: user})
		} else {
			r.Header.Set("X-API-Key", "rp-"+user)
		}
		if header {
			r.Header.Set("X-Skill-Credential", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "test-") {
			t.Fatalf("credential response status %d, expected %d", w.Code, status)
		}
		return w.Body.String()
	}
	call("PUT", "test-valid", 403, false, true)
	call("PUT", "test-valid", 403, true, false)
	call("PUT", "test-valid", 200, true, true)
	before, err := key.Load(ctx, user)
	if err != nil || before.Key != "test-valid" {
		t.Fatal("failed open")
	}
	var ciphertext string
	if err = db.SQL.QueryRow("SELECT sealed FROM skill_credentials WHERE user_id=$1", user).Scan(&ciphertext); err != nil || !secretbox.IsSealed(ciphertext) || strings.Contains(ciphertext, before.Key) {
		t.Fatal("plaintext found")
	}
	if b, e := key.Load(ctx, "someone-else"); e != nil || b.Key != "" {
		t.Fatal("cross account access")
	}
	host.SKU = "other"
	if b, e := host.Credential(Credential{ID: key.ID}).Load(ctx, user); e != nil || b.Key != "" {
		t.Fatal("cross pack access")
	}
	call("PUT", "test-invalid", 422, true, true)
	if got, e := key.Load(ctx, user); e != nil || got != before {
		t.Fatal("lost previous binding")
	}
	call("PUT", "test-second", 200, true, true)
	if got, e := key.Load(ctx, user); e != nil || got.Key != "test-second" || got.Revision == before.Revision {
		t.Fatal("rotation failed")
	}
	if !strings.Contains(call("GET", "", 200, true, false), `"bound":true`) {
		t.Fatal("missing status")
	}
	call("DELETE", "", 200, true, true)
	if b, e := key.Load(ctx, user); e != nil || b.Key != "" {
		t.Fatal("delete failed")
	}
}

func TestJobLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checks, runs := 0, 0
	host := Host{SKU: "example", Owned: func(context.Context) bool { checks++; return checks == 2 }}
	host.run(ctx, Job{Name: "probe", Every: time.Millisecond, Check: func(context.Context, time.Time) error { runs++; cancel(); return nil }})
	if checks != 2 || runs != 1 {
		t.Fatal(checks, runs)
	}
}
