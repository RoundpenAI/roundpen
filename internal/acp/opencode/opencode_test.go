package opencode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

func TestChooseModel(t *testing.T) {
	row := func(provider, id, prefix string, price int) string {
		return fmt.Sprintf("%s/%s\n"+`{"id":%q,"providerID":%q,"status":"active","api":{"id":%q,"url":"https://opencode.ai/inference/%sopenai/v1"},"capabilities":{"toolcall":true},"cost":{"input":0,"output":0,"cache":{"write":%d}}}`+"\n", provider, id, id, provider, id, prefix, price)
	}
	free := row(ID, preferred[0], "", 0)
	goModel := row(GoID, "kimi-k3", "go/", 1)
	for _, tc := range []struct{ data, executor, want string }{
		{free, ID, ID + "/" + preferred[0]},
		{row(ID, preferred[0], "", 1), ID, ""},
		{strings.Replace(free, "\"output\":0,", "", 1), ID, ""},
		{strings.Replace(free, "opencode.ai", "example.org", 1), ID, ""},
		{strings.Replace(free, "active", "deprecated", 1), ID, ""},
		{goModel, ID, ""},
		{free, "opencode-go/kimi-k3", ""},
		{goModel, "opencode-go/glm-5.4", ""},
		{goModel, "opencode-go/kimi-k3", "opencode-go/kimi-k3"},
		{goModel, "opencode-go/unknown", ""},
		{free, "opencode/paid", ""},
	} {
		if got := selectModel([]byte(tc.data), tc.executor); got != tc.want {
			t.Errorf("%s got %q want %q", tc.executor, got, tc.want)
		}
	}
}

type response func(*http.Request) (*http.Response, error)

func (f response) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const fixtureUsage = `{"usage":{"rolling":{"percent":24,"status":"ok"},"weekly":{"percent":5,"status":"ok"},"monthly":{"percent":10,"status":"ok"}}}`
const fixtureKey = "fixture-only-not-a-real-key"

func mockClient(t *testing.T, status int, body string) *http.Client {
	return &http.Client{Transport: response(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://opencode.ai/inference/go/v1/usage" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+fixtureKey {
			t.Fatal("unexpected usage request")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func TestUsageNoPaidFallback(t *testing.T) {
	for _, tc := range []struct {
		status  int
		body    string
		want    error
		limited bool
	}{
		{401, "invalid", ErrKey, false}, {403, "unsubscribed", ErrPlan, false}, {500, "failed", ErrUsage, false},
		{200, "{}", ErrUsage, false}, {200, fixtureUsage, nil, false}, {200, strings.Replace(fixtureUsage, "ok", "rate-limited", 1), nil, true},
	} {
		u, err := usage(t.Context(), fixtureKey, mockClient(t, tc.status, tc.body))
		if err != tc.want || (err == nil && u.Limited() != tc.limited) {
			t.Fatalf("%d: usage=%+v err=%v", tc.status, u, err)
		}
	}
	if _, err := usage(t.Context(), fixtureKey+"\nsecond", nil); err != ErrKey {
		t.Fatal("unexpected control character accepted")
	}
}

func TestPersonalKeyIsolation(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("needs disposable PostgreSQL")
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
	owner := uuid.NewString()
	if _, err = db.SQL.ExecContext(ctx, "INSERT INTO users(username,api_key) VALUES($1,$1)", owner); err != nil {
		t.Fatal(err)
	}
	defer db.SQL.ExecContext(context.Background(), "DELETE FROM users WHERE username=$1", owner)
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	a := Accounts{DB: db.SQL, Box: box}
	old := client
	client = mockClient(t, 200, fixtureUsage)
	defer func() { client = old }()
	if _, err = a.Connect(ctx, owner, fixtureKey); err != nil {
		t.Fatal(err)
	}
	var sealed string
	if err = db.SQL.QueryRowContext(ctx, "SELECT api_key FROM user_opencode_go WHERE user_id=$1", owner).Scan(&sealed); err != nil || !secretbox.IsSealed(sealed) || strings.Contains(sealed, fixtureKey) {
		t.Fatal("key not sealed", err)
	}
	if k, u, err := a.Check(ctx, owner); err != nil || k != fixtureKey || u.Rolling.Percent != 24 {
		t.Fatal("owner lookup failed", err)
	}
	if k, _, err := a.Check(ctx, "other"); !errors.Is(err, ErrMissing) || k != "" {
		t.Fatal("unexpected account access")
	}
	if p, err := a.Preferences(ctx, owner); err != nil || p != (Preferences{}) {
		t.Fatal("opt-in required", p, err)
	}
	if err := a.SavePreferences(ctx, owner, Preferences{Worker: "opencode-go/bogus"}); err == nil {
		t.Fatal("accepted unknown Go model")
	}
	chosen := Preferences{Routine: ID, Worker: "opencode-go/kimi-k3"}
	if err := a.SaveChatExecutor(ctx, owner, chosen.Worker); err != nil {
		t.Fatal(err)
	}
	if err := a.SavePreferences(ctx, owner, chosen); err != nil {
		t.Fatal(err)
	}
	if got, err := a.ChatExecutor(ctx, owner); err != nil || got != chosen.Worker {
		t.Fatal("chat selection changed with background settings", got, err)
	}
	if err := a.SaveChatExecutor(ctx, owner, ID); err != nil {
		t.Fatal(err)
	}
	if p, err := a.Preferences(ctx, owner); err != nil || p != chosen {
		t.Fatal(p, err)
	}
	if p, err := a.Preferences(ctx, "other"); err != nil || p != (Preferences{}) {
		t.Fatal("cross-account preferences", p, err)
	}
	if err = a.Disconnect(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.Check(ctx, owner); err != ErrMissing {
		t.Fatal("disconnect failed", err)
	}
	if err := a.SaveChatExecutor(ctx, owner, chosen.Worker); !errors.Is(err, ErrMissing) {
		t.Fatal("unbound Go chat model", err)
	}
	if err := a.SavePreferences(ctx, owner, Preferences{Routine: "opencode-go/kimi-k3"}); !errors.Is(err, ErrMissing) {
		t.Fatal("unbound model", err)
	}
	if err := a.SavePreferences(ctx, owner, Preferences{}); err != nil {
		t.Fatal(err)
	}
}

func TestFreeMonitorStopsTerminalRefusal(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/opencode/log", 0700); err != nil {
		t.Fatal(err)
	}
	record := `timestamp=now level=ERROR run=fixture message="stream error" providerID=opencode modelID=test error.error="AI_APICallError: Free usage limit reached. private diagnostic"`
	if err := os.WriteFile(root+"/opencode/log/test.log", []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", freeMonitor+"\n"+`
 XDG_DATA_HOME=$1
 cli=fixture
 timeout(){ exec sleep 12; }
 run_free
 `, "fixture", root)
	b, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(b), "ROUNDPEN_OPENCODE_FREE_LIMIT") || strings.Contains(string(b), "private") {
		t.Fatalf("unexpected refusal signal: %q %v %v", b, err, ctx.Err())
	}
}
