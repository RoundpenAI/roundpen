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
	"github.com/RoundpenAI/roundpen/internal/storage"
)

func TestOpenCodeFreeChatDefault(t *testing.T) {
	store, db := commandTestStore(t)
	ctx := context.Background()
	owner := fmt.Sprintf("chat-test-%d", time.Now().UnixNano())
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO users (username, api_key, role) VALUES ($1,$1,'user')`, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.SQL.ExecContext(ctx, "DELETE FROM users WHERE username=$1", owner) })
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO assistants (id, user_id, name, capabilities, network_tier)
		VALUES ($1,$1,'chat-test','{"shell":false}','all')`, owner); err != nil {
		t.Fatal(err)
	}
	sess, err := store.Create(ctx, owner, "chat", DefaultAssistantProvider, "", owner)
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.CreateKind(ctx, owner, "job", DefaultAssistantProvider, "", owner, "worker")
	if err != nil {
		t.Fatal(err)
	}

	// No secret box and no provider credentials are available.
	h := &Handler{Store: store, OpenCode: &opencode.Accounts{DB: db.SQL}}
	mux := http.NewServeMux()
	h.Mount(mux)
	request := func(user, path, body string, status int) map[string]any {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPut
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != "" {
			role := storage.RoleUser
			if user != owner {
				role = storage.RoleAdmin
			}
			r = r.WithContext(auth.WithUser(ctx, &storage.User{Username: user, Role: role}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var result map[string]any
		if status == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}

	const path = "/v1/me/opencode-chat"
	chat := "/v1/agent-sessions/" + sess.ID
	request("", path, "", http.StatusUnauthorized)
	if request(owner, path, "", 200)["executor"] != "" {
		t.Fatal("must be opt-in")
	}
	request(owner, path, `{"executor":"opencode"}`, 200)
	for _, invalid := range []string{`{}`, `{"executor":"opencode","apiKey":"unused"}`, `{"executor":"opencode-go/unknown"}`, `{"executor":"opencode-go/kimi-k3"}`} {
		request(owner, path, invalid, 400)
	}
	if request(owner, path, "", 200)["executor"] != "opencode" || request(owner, chat, "", 200)["defaultExecutor"] != "opencode" {
		t.Fatal("free choice missing after rejected updates")
	}
	if request("admin", path, "", 200)["executor"] != "" || request("admin", chat, "", 200)["defaultExecutor"] != nil {
		t.Fatal("owner preference leaked across accounts")
	}
	if request(owner, "/v1/agent-sessions/"+job.ID, "", 200)["defaultExecutor"] != nil {
		t.Fatal("chat preference applied to background jobs")
	}
	request(owner, path, `{"executor":""}`, 200)
	if request(owner, chat, "", 200)["defaultExecutor"] != nil {
		t.Fatal("chat preference not cleared")
	}
}
