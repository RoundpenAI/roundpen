package agentapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/browsetask"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

// Queue recovery is process-wide. Shadow its table so tests cannot claim
// or interrupt another application's tasks, even on a shared test cluster.
func isolateQueue(t *testing.T, db *sql.DB) {
	t.Helper()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), `CREATE TEMP TABLE browser_tasks (LIKE public.browser_tasks INCLUDING ALL)`); err != nil {
		t.Fatal(err)
	}
}

func TestChromeBrowserTaskRoundtrip(t *testing.T) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("requires local Chrome")
	}
	r, store, tickets, aid := permTicketRunner(t, nil)
	isolateQueue(t, store.DB)
	user := r.session.UserID
	h := r.handler
	h.Log = slog.Default()
	h.Tasks = &browsetask.Store{DB: store.DB}
	h.Envs = newBrowserHandler("host", "", "").Envs
	h.Hub = browser.NewHub(t.TempDir(), nil)
	box, _ := secretbox.New(make([]byte, 32))
	if err := h.Hub.ConfigureStorage(box); err != nil {
		t.Fatal(err)
	}
	defer h.Hub.Close()
	h.Hub.OnVerification = h.BrowserVerification
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	var visits, models atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			visits.Add(1)
			fmt.Fprint(w, `<input autocomplete="one-time-code" value="735192"><p>OTP-secret</p>`)
		}
	}))
	defer site.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		if strings.Contains(string(data), "735192") || strings.Contains(string(data), "OTP-secret") || !strings.Contains(string(data), "receipt-67") {
			t.Errorf("report model input includes OTP=%t, private=%t, receipt=%t", strings.Contains(string(data), "735192"), strings.Contains(string(data), "OTP-secret"), strings.Contains(string(data), "receipt-67"))
		}
		models.Add(1)
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已读取回执 receipt-67"}}]}`)
	}))
	defer model.Close()
	h.ACP = manager.New(nil, nil, providers.Default(), manager.SysDeps{
		History: store, BrowserHub: h.Hub, BrowserSlots: h.Envs,
		LLM: func(string) sysagent.LLMConfig {
			return sysagent.LLMConfig{BaseURL: model.URL + "/llmgw/openai", APIKey: "test", Model: "m"}
		},
		PolicyFor: func(context.Context, string, string) *policy.Profile {
			return &policy.Profile{NetworkTier: policy.NetworkAll, Capabilities: policy.Caps{Browser: true}}
		},
	})
	h.BrowserAssistant = func(context.Context, string, string) (string, error) { return aid, nil }
	mux := http.NewServeMux()
	h.mountTasks(mux)
	h.mountBrowser(mux)
	call := func(path, body string, code int) []byte {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req = req.WithContext(requestWithUser(user).Context())
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("status=%d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	var chat string
	for range 2 {
		var response struct{ SessionID, AssistantID string }
		raw := call("/v1/browser-tasks", fmt.Sprintf(`{"kind":"verify","url":%q,"requestId":"fixture","expectedText":"receipt-67"}`, site.URL), 201)
		if err := json.Unmarshal(raw, &response); err != nil || response.AssistantID != aid || response.SessionID == "" || chat != "" && chat != response.SessionID {
			t.Fatalf("session not idempotent: %s", raw)
		}
		chat = response.SessionID
	}
	defer h.ACP.Stop(chat)
	defer h.deleteRunner(chat)
	task, err := h.Tasks.Claim(ctx)
	if err != nil || task == nil || task.SessionID != chat {
		t.Fatalf("task claim %v %v", task, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.runBrowserTask(ctx, storage.NewUserStore(&storage.DB{SQL: store.DB}), task)
	}()
	key := userenv.BrowserKey(user)
	for {
		list, err := tickets.ListPendingByUser(ctx, user)
		if err == nil && len(list) == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-done:
			t.Fatal("task returned before human verification")
		case <-time.After(50 * time.Millisecond):
		}
	}
	st := h.Hub.AgentStatus(key, chat)
	if !st.Takeover || st.Reason != "otp" || models.Load() != 0 {
		t.Fatalf("private handoff missing: %+v", st)
	}
	if _, err := h.Hub.EnsureAgent(ctx, key, chat, false); err != browser.ErrTakeover {
		t.Fatal("agent read private page")
	}
	body := fmt.Sprintf(`{"enabled":false,"pageId":%q}`, st.PageID)
	path := "/v1/agent-sessions/" + chat + "/browser/takeover"
	call(path, body, 409)
	eng, err := h.Hub.AgentEngine(key, chat, st.PageID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Evaluate(ctx, `document.body.innerHTML='<p>receipt-67</p><button onclick="document.title=1">提交</button>'`); err != nil {
		t.Fatal(err)
	}
	call(path, body, 200)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-done:
	}
	tasks, err := h.Tasks.ListByUser(ctx, user, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("list %v %v", tasks, err)
	}
	if tasks[0].Status != "finished" || tasks[0].AssistantID != aid || !strings.Contains(string(tasks[0].Report), "200") || !strings.Contains(string(tasks[0].Report), "matched") || visits.Load() != 1 || models.Load() != 1 {
		t.Fatalf("status=%s report=%s visits=%d reports=%d", tasks[0].Status, tasks[0].Report, visits.Load(), models.Load())
	}
	if title, _ := eng.Title(ctx); title != "" {
		t.Fatal("clicked a control during exploration")
	}
	if list, err := tickets.ListPendingByUser(ctx, user); err != nil || len(list) > 0 {
		t.Fatal("verification ticket left open")
	}
	if another, err := h.Tasks.Claim(ctx); err != nil || another != nil {
		t.Fatal("duplicate claim")
	}
}

func TestInspectionQueueAndRecovery(t *testing.T) {
	r, store, _, aid := permTicketRunner(t, nil)
	isolateQueue(t, store.DB)
	q := &browsetask.Store{DB: store.DB}
	ctx := t.Context()
	user := r.session.UserID
	enqueue := func(key string) *browsetask.Task {
		t.Helper()
		task, err := q.Enqueue(ctx, user, aid, "sysadmin", "verify", "https://example.test", "verify", "read", key, browsetask.Report{Temporary: true})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	first := enqueue("first")
	if enqueue("first").SessionID != first.SessionID {
		t.Fatal("request replayed")
	}
	second := enqueue("second")
	var count int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_sessions WHERE user_id=$1`, user).Scan(&count); err != nil || count != 3 {
		t.Fatalf("stray chat: %d %v", count, err)
	}
	task, err := q.Claim(ctx)
	if err != nil || task == nil || task.ID != first.ID {
		t.Fatalf("claim: %v %v", task, err)
	}
	if err = q.Verification(ctx, task.SessionID, "otp"); err != nil {
		t.Fatal(err)
	}
	if task, err = q.Claim(ctx); err != nil || task != nil {
		t.Fatal("concurrent job acquired same user's browser")
	}
	if err = q.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if task, err = q.Claim(ctx); err != nil || task == nil || task.ID != second.ID {
		t.Fatal("unsafe restart")
	}
	if err = q.Verification(ctx, first.SessionID, ""); err != nil {
		t.Fatal(err)
	}
	tasks, err := q.ListByUser(ctx, user, 5)
	if err != nil || len(tasks) != 2 || tasks[1].Status != "interrupted" {
		t.Fatal("late verification revived abandoned task")
	}
}
