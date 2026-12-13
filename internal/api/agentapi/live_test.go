package agentapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

type testSlot struct {
	sandbox.Manager
	owner string
	calls atomic.Int32
}

func (s *testSlot) EnsureAgent(ctx context.Context, owner string) (*sandbox.Sandbox, error) {
	a, ok := authz.From(ctx)
	if !ok || a.Admin || a.Username != s.owner || owner != s.owner {
		return nil, fmt.Errorf("wrong execution actor")
	}
	return &sandbox.Sandbox{ID: "slot"}, nil
}

func (s *testSlot) Exec(ctx context.Context, id string, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	s.calls.Add(1)
	p := policy.FromContext(ctx)
	if id != "slot" || p == nil || !p.Capabilities.Shell || p.NetworkTier != policy.NetworkDevSites || req.WorkDir != "/workspace" {
		return nil, fmt.Errorf("invalid tool scope")
	}
	return &sandbox.ExecResult{Stdout: []byte("from-slot")}, nil
}

// Run real ACP pipes, HTTP, WebSocket and PostgreSQL. Only the model and
// container calls are fakes. Reuse the model's tool ID across separate turns.
func TestApprovalReconnectAndRevocation(t *testing.T) {
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	name := "approval-" + uuid.NewString()[:10]
	user := &storage.User{Username: name, Role: storage.RoleUser}
	if _, err = db.SQL.ExecContext(ctx, `INSERT INTO users (username,email,role,api_key,created_at,updated_at) VALUES ($1,$2,'user',$3,now(),now())`, name, name+"@example.com", "rp-"+name); err != nil {
		t.Fatal(err)
	}
	defer db.SQL.ExecContext(context.Background(), "DELETE FROM users WHERE username=$1", name)
	results := make(chan string, 10)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if n := len(body.Messages); n > 0 && body.Messages[n-1].Role == "tool" {
			results <- body.Messages[n-1].Content
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"r1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"pwd\"}"}}]}}]}`)
	}))
	defer model.Close()
	slot := &testSlot{owner: name}
	sessions := &agentsession.Store{DB: db.SQL}
	assistants := &assistant.Store{DB: db.SQL}
	tickets := &assistticket.Store{DB: db.SQL}
	denials := &policy.DenialStore{DB: db.SQL}
	m := manager.New(nil, slot, nil, manager.SysDeps{AgentSlots: slot, LoopbackBase: model.URL, Policy: assistants.ExecutionPolicy(sessions, nil), Denials: denials})
	h := &Handler{Store: sessions, Assistants: assistants, Tickets: tickets, ACP: m}
	mux := http.NewServeMux()
	h.Mount(mux)
	(&assistant.Handler{Store: assistants, Sessions: sessions, Tickets: tickets, Denials: denials}).Mount(mux)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := user
		if r.Header.Get("X-Other") != "" {
			u = &storage.User{Username: "other", Role: storage.RoleAdmin}
		}
		mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), u)))
	}))
	defer server.Close()
	sess, err := h.StartForAssistant(ctx, user, "", "approval")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(sess.ID)
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/agent-sessions/" + sess.ID + "/ws"
	if c, r, err := websocket.DefaultDialer.DialContext(ctx, url, http.Header{"X-Other": {"yes"}}); err == nil || r == nil || r.StatusCode != 403 {
		if c != nil {
			c.Close()
		}
		t.Fatal("other account could observe or operate session")
	}
	var ws *websocket.Conn
	read := func(want string) wsOut {
		t.Helper()
		ws.SetReadDeadline(time.Now().Add(8 * time.Second))
		for {
			var out wsOut
			if err := ws.ReadJSON(&out); err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			if out.Type == want {
				return out
			}
			if out.Type != "event" {
				t.Fatalf("wanted %s, got %+v", want, out)
			}
		}
	}
	connect := func() {
		t.Helper()
		ws, _, err = websocket.DefaultDialer.DialContext(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		conn := ws
		t.Cleanup(func() { _ = conn.Close() })
		read("hello")
	}
	send := func(v wsIn) {
		t.Helper()
		if err := ws.WriteJSON(v); err != nil {
			t.Fatal(err)
		}
	}
	decide := func(id, body string) int {
		resp, err := server.Client().Post(server.URL+"/v1/assist-tickets/"+id+"/resolve", "application/json", strings.NewReader(body))
		if err != nil {
			t.Error(err)
			return 0
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	checkResult := func(want string, calls int32) {
		t.Helper()
		read("done")
		select {
		case result := <-results:
			if !strings.Contains(result, want) || slot.calls.Load() != calls {
				t.Fatalf("tool result=%q, count=%d", result, slot.calls.Load())
			}
		default:
			t.Fatal("no tool response")
		}
	}
	connect()
	prompt := wsIn{Type: "prompt", Text: "workspace path"}
	send(prompt)
	req := read("permission_request")
	if slot.calls.Load() != 0 || req.TicketID == "" || req.Title != "Bash" || fmt.Sprint(req.Event) != "map[command:pwd]" {
		t.Fatalf("approval before execution: %+v", req)
	}
	ws.Close()
	connect()
	if read("permission_request").TicketID != req.TicketID {
		t.Fatal("lost approval on reconnect")
	}
	send(prompt)
	if !strings.Contains(read("error").Message, "busy") {
		t.Fatal("accepted concurrent prompt")
	}
	if code := decide(req.TicketID, `{"resolution":"allow_once","optionId":"allow_all"}`); code != 400 {
		t.Fatalf("upgraded single approval: %d", code)
	}
	const approve = `{"resolution":"allow_once","optionId":"allow"}`
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() { codes <- decide(req.TicketID, approve) }()
	}
	if a, b := <-codes, <-codes; !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatalf("racing approvals: %d, %d", a, b)
	}
	read("permission_resolved")
	checkResult("from-slot", 1)

	send(prompt)
	second := read("permission_request")
	if second.TicketID == req.TicketID || decide(second.TicketID, `{"resolution":"reject"}`) != 200 {
		t.Fatal("invalid second decision")
	}
	read("permission_resolved")
	checkResult("rejected", 1)

	send(prompt)
	third := read("permission_request")
	if _, err := assistants.Update(ctx, sess.AssistantID, assistant.UpdateInput{Capabilities: &assistant.Capabilities{}}); err != nil {
		t.Fatal(err)
	}
	if decide(third.TicketID, approve) != 200 {
		t.Fatal("approval failed")
	}
	read("permission_resolved")
	checkResult("policy denied", 1)
	send(wsIn{Type: "auto", Enabled: true})
	send(prompt)
	checkResult("policy denied", 1)
	if rows, err := denials.ListByAssistant(ctx, sess.AssistantID, 10); err != nil || len(rows) != 2 || rows[0].Target != "shell" {
		t.Fatalf("denials: %+v, %v", rows, err)
	}

	var tools int
	if err := db.SQL.QueryRowContext(ctx, `SELECT count(DISTINCT meta->>'toolId') FROM agent_messages WHERE session_id=$1 AND role='tool'`, sess.ID).Scan(&tools); err != nil || tools != 4 {
		t.Fatalf("expected four distinct calls even with a repeated model ID: %d, %v", tools, err)
	}
	if _, err := assistants.Update(ctx, sess.AssistantID, assistant.UpdateInput{Capabilities: &assistant.Capabilities{Shell: true}}); err != nil {
		t.Fatal(err)
	}
	send(wsIn{Type: "auto", Enabled: false})
	send(prompt)
	pending := read("permission_request")
	send(wsIn{Type: "cancel"})
	if completed := read("permission_resolved"); completed.TicketID != pending.TicketID || completed.Message != "" {
		t.Fatal("wrong cancellation")
	}
	if code := decide(pending.TicketID, approve); code != 409 || slot.calls.Load() != 1 {
		t.Fatalf("resumed cancelled tool: status %d, calls %d", code, slot.calls.Load())
	}
}
