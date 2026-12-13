package agentapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

// Neither the chat nor the browser has a sandbox manager in this test.
func TestBrowserTaskWithoutSandbox(t *testing.T) {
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
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	name := "browser-" + uuid.NewString()[:10]
	user := &storage.User{Username: name, Role: storage.RoleUser}
	if _, err := db.SQL.ExecContext(ctx, "INSERT INTO users (username,email,role,api_key,created_at,updated_at) VALUES ($1,$2,'user',$3,now(),now())", name, name+"@example.org", "rp-"+name); err != nil {
		t.Fatal(err)
	}
	defer db.SQL.ExecContext(ctx, "DELETE FROM users WHERE username=$1", name)
	sessions := &agentsession.Store{DB: db.SQL}
	assistants := &assistant.Store{DB: db.SQL}
	hub := browser.NewHub(t.TempDir(), nil)
	defer hub.Close()
	m := manager.New(nil, nil, nil, manager.SysDeps{BrowserHub: hub, Policy: assistants.ExecutionPolicy(sessions, nil)})
	h := &Handler{Store: sessions, Assistants: assistants, ACP: m, Hub: hub}
	mux := http.NewServeMux()
	h.Mount(mux)
	request := func(actor *storage.User, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, actor), method, path, strings.NewReader(body))
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d, body=%s", method, path, w.Code, w.Body)
		}
		return w
	}
	a, err := assistants.EnsureSystem(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"kind":"explore","url":"https://example.org"}`
	request(user, "POST", "/v1/browser-tasks", body, http.StatusForbidden)
	tier := assistant.NetworkAll
	if _, err := assistants.Update(ctx, a.ID, assistant.UpdateInput{NetworkTier: &tier, Capabilities: &assistant.Capabilities{Browser: true}}); err != nil {
		t.Fatal(err)
	}
	request(user, "POST", "/v1/browser-tasks", body, http.StatusServiceUnavailable)
	if rows, err := sessions.ListByUser(ctx, name, 10); err != nil || len(rows) != 0 {
		t.Fatalf("unconfigured browser created sessions: %v %v", rows, err)
	}
	hub.SetConfig(&config.Config{CDP: config.CDPConfig{Provider: "remote", Endpoint: "ws://browserless.invalid:3000"}})
	w := request(user, "POST", "/v1/browser-tasks", body, http.StatusCreated)
	var task struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.SessionID == "" {
		t.Fatalf("task: %s", w.Body)
	}
	defer m.Stop(task.SessionID)
	key := browser.AgentBrowserID(task.SessionID)
	path := "/v1/agent-sessions/" + task.SessionID + "/browser"
	w = request(user, "GET", path, "", http.StatusOK)
	if !strings.Contains(w.Body.String(), key) || hub.StatusEx(key).Attached {
		t.Fatalf("expected detached chat: %s", w.Body)
	}
	other := &storage.User{Username: "other", Role: storage.RoleAdmin}
	request(other, "GET", path+"/screenshot", "", http.StatusForbidden)
	request(user, "POST", path+"/input", `{"type":"click"}`, http.StatusConflict)
	if !browser.ChromeOnPATH() {
		return
	}
	hub.SetConfig(&config.Config{CDP: config.CDPConfig{Provider: "host"}})
	request(user, "POST", path+"/takeover", `{"enabled":true}`, http.StatusOK)
	w = request(user, "GET", path+"/screenshot", "", http.StatusOK)
	if !hub.Takeover(key) || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatal("takeover did not return a screenshot from this chat")
	}
	if _, err := assistants.Update(ctx, a.ID, assistant.UpdateInput{Capabilities: &assistant.Capabilities{}}); err != nil {
		t.Fatal(err)
	}
	request(user, "GET", path+"/screenshot", "", http.StatusForbidden)
	request(user, "DELETE", "/v1/agent-sessions/"+task.SessionID, "", http.StatusNoContent)
	if hub.StatusEx(key).Attached {
		t.Fatal("deleting chat left browser attached")
	}
}
