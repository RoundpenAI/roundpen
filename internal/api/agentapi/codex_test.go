package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

const fixtureLogin = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":"fixture-id","access_token":"fixture-access","refresh_token":"fixture-refresh","account_id":"fixture-account"}}`

type codexSandbox struct{ sandbox.Manager }

func (codexSandbox) Exec(_ context.Context, _ string, r sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	if r.Cmd[0] == "/usr/bin/head" {
		return &sandbox.ExecResult{Stdout: []byte(strings.ReplaceAll(fixtureLogin, "fixture-refresh", "rotated-refresh"))}, nil
	}
	return &sandbox.ExecResult{}, nil
}

func TestCodexPersonalLogin(t *testing.T) {
	_, db := commandTestStore(t)
	owner := fmt.Sprintf("codex-%d", time.Now().UnixNano())
	ctx := t.Context()
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO users(username,api_key,role) VALUES($1,$1,'user')`, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.SQL.Exec("DELETE FROM users WHERE username=$1", owner) })
	box, err := secretbox.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	a := &opencode.Accounts{DB: db.SQL, Box: box}
	h := &Handler{OpenCode: a}
	mux := http.NewServeMux()
	h.Mount(mux)
	request := func(user, method, file string, status int, want bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"auth": file})
		r := httptest.NewRequest(method, "/v1/me/codex", strings.NewReader(string(body)))
		if user != "" {
			r = r.WithContext(auth.WithUser(ctx, &storage.User{Username: user}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "fixture") {
			t.Fatalf("%s status %d", method, w.Code)
		}
		if status == 200 && strings.TrimSpace(w.Body.String()) != fmt.Sprintf(`{"connected":%t}`, want) {
			t.Fatal("unexpected projection")
		}
	}
	request("", "GET", "", 401, false)
	request(owner, "GET", "", 200, false)
	request(owner, "PUT", `{"OPENAI_API_KEY":"fixture"}`, 400, false)
	request(owner, "PUT", strings.Replace(fixtureLogin, "null", `"fixture"`, 1), 400, false)
	request(owner, "PUT", fixtureLogin, 200, true)
	request(owner, "GET", "", 200, true)
	request("other", "GET", "", 200, false)
	if err := a.SaveChatExecutor(ctx, owner, "codex"); err != nil {
		t.Fatal(err)
	}
	if err := a.SavePreferences(ctx, owner, opencode.Preferences{Worker: "codex"}); err == nil {
		t.Fatal("background access")
	}
	var sealed string
	if err := db.SQL.QueryRow("SELECT auth FROM user_codex WHERE user_id=$1", owner).Scan(&sealed); err != nil || !secretbox.IsSealed(sealed) || strings.Contains(sealed, "fixture") {
		t.Fatal("unsealed login")
	}
	prepare := func(want string) func() error {
		t.Helper()
		login, err := a.PrepareCodex(ctx, codexSandbox{}, "sandbox", owner)
		if err != nil || login.Provider.ID != "codex" || strings.Contains(strings.Join(login.Provider.Args, " "), "fixture") || !strings.HasPrefix(login.Cwd, "/tmp/") || !strings.Contains(login.Prelude, want) || strings.Count(login.Prelude, "\n") != 1 {
			t.Fatal("bad launch", err)
		}
		if _, err := a.PrepareCodex(ctx, codexSandbox{}, "sandbox", owner); err == nil {
			t.Fatal("concurrent token rotation")
		}
		return func() error { defer login.Close(); return login.SyncLogin() }
	}
	if err := prepare("fixture-refresh")(); err != nil {
		t.Fatal(err)
	}
	late := prepare("rotated-refresh")
	request(owner, "DELETE", "", 200, false)
	if err := late(); err != nil {
		t.Fatal(err)
	}
	request(owner, "GET", "", 200, false)
	if err := a.SaveChatExecutor(ctx, owner, "codex"); err == nil {
		t.Fatal("missing login")
	}
}
