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
	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

func TestOpenCodeChatDefaults(t *testing.T) {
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
	// Only the administrator's service exists. No personal subscription or key.
	reg, err := settingitems.NewRegistry([]settingitems.KindDef{llmgw.Kind()}, llmgw.Slots())
	if err != nil {
		t.Fatal(err)
	}
	cat := settingitems.NewCatalog(settingitems.NewMemoryStore(nil), reg)
	if err := cat.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	h.OpenCode.Items = cat
	item, err := cat.Save(ctx, settingitems.Item{Kind: settingitems.KindLLM, ID: "office", Name: "Team Go", Enabled: true,
		Config: map[string]any{"vendor": "opencode-go", "apiKey": "fixture-upstream", "defaultModel": "glm-5.4"}})
	if err != nil {
		t.Fatal(err)
	}
	const selected = "opencode-system/opencode-go/office/glm-5.4"
	serviceList := request(owner, path, "", 200)["services"].([]any)
	if len(serviceList) != 1 || serviceList[0].(map[string]any)["executor"] != selected {
		t.Fatal(serviceList)
	}
	payload := `{"executor":"` + selected + `"}`
	request(owner, path, payload, 200)
	result := request(owner, chat, "", 200)
	if result["defaultExecutor"] != selected || result["openCodeServices"] == nil || strings.Contains(fmt.Sprint(result), "fixture-upstream") {
		t.Fatal("missing public selection or exposed key")
	}
	if request("admin", chat, "", 200)["openCodeServices"] != nil {
		t.Fatal("another user's service list leaked")
	}
	request(owner, path, `{"executor":"opencode-system/opencode/office/glm-5.4"}`, 400)
	// A retry uses the saved service, even if the current picker is on free.
	run := &runner{ctx: ctx, handler: h, session: sess}
	original, err := run.beginTrackedRun(ctx, "test", "", "", map[string]string{"executor": selected})
	if err != nil {
		t.Fatal(err)
	}
	run.finishTrackedRun(ctx, "finished", "end_turn")
	retry, err := run.beginTrackedRun(ctx, "ignored", "", original.ID, map[string]string{"executor": opencode.ID})
	if err != nil || retry.Executor != selected || run.openCodeCtx != nil {
		t.Fatal("system retry entered CLI or changed model", err)
	}
	run.finishTrackedRun(ctx, "finished", "end_turn")
	item.Enabled = false
	if _, err := cat.Save(ctx, item); err != nil {
		t.Fatal(err)
	}
	request(owner, path, payload, 400)
	if _, err := run.beginTrackedRun(ctx, "ignored", "", original.ID, nil); err != opencode.ErrService {
		t.Fatal("stale retry accepted", err)
	}
	if result := request(owner, chat, "", 200); result["defaultExecutor"] != selected || result["openCodeServices"] != nil {
		t.Fatal("stale choice silently replaced")
	}
	request(owner, path, `{"executor":""}`, 200)
	if request(owner, chat, "", 200)["defaultExecutor"] != nil {
		t.Fatal("chat preference not cleared")
	}
	// The Run picker and model settings use the same catalog, including
	// custom deployments and the built-in trial, independent of CLI access.
	if err := llmgw.SeedFree(ctx, cat, llmgw.FreeEnv{}); err != nil {
		t.Fatal(err)
	}
	for _, it := range []settingitems.Item{
		{Kind: settingitems.KindLLM, ID: "ds", Name: "DeepSeek", Enabled: true, Config: map[string]any{"vendor": "deepseek", "apiKey": "fixture-upstream"}},
		{Kind: settingitems.KindLLM, ID: "team", Name: "Team", Enabled: true, Config: map[string]any{"vendor": "custom", "protocol": "openai", "apiKey": "fixture-upstream", "baseUrl": "https://internal.invalid", "defaultModel": "team/v1"}},
	} {
		if _, err := cat.Save(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	if err := cat.SetBindings(ctx, []settingitems.Binding{{Slot: settingitems.SlotLLMSysAgent, ItemID: "ds"}}); err != nil {
		t.Fatal(err)
	}
	choices := request(owner, chat, "", 200)["openCodeServices"].([]any)
	if len(choices) != 3 || strings.Contains(fmt.Sprint(choices), "fixture-upstream") || strings.Contains(fmt.Sprint(choices), "internal.invalid") {
		t.Fatal("unexpected configuration projection", choices)
	}
	for _, choice := range choices {
		entry := choice.(map[string]any)
		if (entry["effective"] == true) != (entry["model"] == "deepseek-flash") {
			t.Fatal("wrong default model", entry)
		}
	}
	request(owner, path, `{"executor":"model-system/custom/team/team/v1"}`, 200)
	request(owner, path, `{"executor":"model-system/custom/team/other"}`, 400)
	request(owner, path, `{"executor":"model-system/deepseek/ds/deepseek-flash"}`, 200)
	pinned, err := run.beginTrackedRun(ctx, "test", "", "", map[string]string{"executor": "model-system/deepseek/ds/deepseek-flash"})
	if err != nil || run.openCodeCtx != nil {
		t.Fatal("DeepSeek entered CLI", err)
	}
	run.finishTrackedRun(ctx, "finished", "end_turn")
	if err := cat.Delete(ctx, settingitems.KindLLM, "ds", true); err != nil {
		t.Fatal(err)
	}
	if err := run.followUp(pinned.ID, "continue"); err != opencode.ErrService {
		t.Fatal("stale service resumed", err)
	}
}
