package agentapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

type stubEnvStore struct{ browserID string }

func (s stubEnvStore) Get(_ context.Context, userID, slot string) (*userenv.Mapping, error) {
	if slot != userenv.SlotBrowser || s.browserID == "" {
		return nil, nil
	}
	return &userenv.Mapping{UserID: userID, Slot: slot, SandboxID: s.browserID}, nil
}

func (s stubEnvStore) List(context.Context, string) ([]userenv.Mapping, error) { return nil, nil }

func (s stubEnvStore) Upsert(context.Context, string, string, string, string) error { return nil }

func (s stubEnvStore) Delete(context.Context, string, string) error { return nil }

func newBrowserHandler(provider, endpoint, staleID string) *Handler {
	return &Handler{Envs: &userenv.Service{
		Store: stubEnvStore{browserID: staleID},
		Cfg: &config.Config{CDP: config.CDPConfig{
			Provider: provider,
			Endpoint: endpoint,
		}},
	}}
}

func requestWithUser(username string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	return r.WithContext(auth.WithUser(r.Context(), &storage.User{Username: username}))
}

func TestHubKeyFollowsProvider(t *testing.T) {
	sess := &agentsession.Session{ID: "sess-1", UserID: "alice"}
	req := requestWithUser("alice")

	// Non-docker providers must ignore a stale managed-container mapping: the
	// key has to match what EnsureBrowser hands out.
	h := newBrowserHandler(config.CDPProviderRemote, "ws://10.10.1.3:3000/chrome", "sandbox-stale")
	if got, want := h.hubKey(req, sess), userenv.BrowserKey("alice"); got != want {
		t.Fatalf("remote hubKey=%q want %q", got, want)
	}
	if got, want := h.ensureHubKey(req, sess), userenv.BrowserKey("alice"); got != want {
		t.Fatalf("remote ensureHubKey=%q want %q", got, want)
	}

	// Docker keeps the mapped container id while one exists.
	h = newBrowserHandler(config.CDPProviderDocker, "", "sandbox-live")
	if got := h.hubKey(req, sess); got != "sandbox-live" {
		t.Fatalf("docker hubKey=%q want sandbox-live", got)
	}
}

func TestEnsureHubKeyNonDockerFallback(t *testing.T) {
	// Remote without an endpoint fails EnsureBrowser; the fallback must be the
	// stable user key, not the stale sandbox mapping.
	h := newBrowserHandler(config.CDPProviderRemote, "", "sandbox-stale")
	sess := &agentsession.Session{ID: "sess-1", UserID: "alice"}
	if got, want := h.ensureHubKey(requestWithUser("alice"), sess), userenv.BrowserKey("alice"); got != want {
		t.Fatalf("ensureHubKey=%q want %q", got, want)
	}
}

func TestEnsureHubKeyDockerFallsBackToMapping(t *testing.T) {
	// Docker EnsureBrowser fails here (no sandbox manager); the mapped id is
	// still the best key to poll.
	h := newBrowserHandler(config.CDPProviderDocker, "", "sandbox-live")
	sess := &agentsession.Session{ID: "sess-1", UserID: "alice"}
	if got := h.ensureHubKey(requestWithUser("alice"), sess); got != "sandbox-live" {
		t.Fatalf("ensureHubKey=%q want sandbox-live", got)
	}
}

func TestHubKeyWithoutEnvsFallsBackToSession(t *testing.T) {
	h := &Handler{}
	sess := &agentsession.Session{ID: "sess-1", UserID: "alice"}
	if got := h.hubKey(httptest.NewRequest(http.MethodGet, "/", nil), sess); got != "sysagent-sess-1" {
		t.Fatalf("hubKey=%q want sysagent-sess-1", got)
	}
}

func TestHubKeyFollowsPersonalBrowserSource(t *testing.T) {
	h := newBrowserHandler(config.CDPProviderDocker, "", "old-container")
	h.Envs.BrowserSource = func(user string) browser.Source {
		if user == "alice" {
			return browser.Source{Provider: config.CDPProviderRemote, Endpoint: "ws://test/chrome"}
		}
		return browser.Source{Provider: config.CDPProviderDocker}
	}
	req, sess := requestWithUser("alice"), &agentsession.Session{ID: "s", UserID: "alice"}
	if key := h.hubKey(req, sess); key != userenv.BrowserKey("alice") || key != h.ensureHubKey(req, sess) {
		t.Fatalf("status and input disagree about user browser: %s", key)
	}
}

// Exercise the actual HTTP handlers, ownership checks and CDP input against
// an isolated local page. No external sites, credentials or model are needed.
func TestChromeBrowserPanelInput(t *testing.T) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("set CHROME_PATH to test browser input")
	}
	runner, _ := commandTestRunner(t)
	h, chat := runner.handler, runner.session
	h.Hub = browser.NewHub(t.TempDir(), nil)
	t.Cleanup(h.Hub.Close)
	key := browser.AgentBrowserID(chat.ID)
	h.Hub.SetSource(key, browser.Source{Provider: "host"})
	session, err := h.Hub.EnsureAgent(t.Context(), key, chat.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	err = session.Engine.Navigate(t.Context(), "data:text/html;charset=utf-8,"+
		`<input style="position:absolute;left:300px;top:180px" onkeydown="if(event.key==='Enter')document.title=this.value">`)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.mountBrowser(mux)
	call := func(path, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, "/v1/agent-sessions/"+chat.ID+"/browser"+path, strings.NewReader(body))
		req = req.WithContext(requestWithUser(chat.UserID).Context())
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("%s: code %d, want %d: %s", path, res.Code, code, res.Body.String())
		}
		return res
	}
	var st browser.AgentPageStatus
	if err := json.Unmarshal(call("", "", 200).Body.Bytes(), &st); err != nil || !st.Attached || st.PageID == "" {
		t.Fatalf("missing preview: %+v, %v", st, err)
	}
	call("/screenshot?pageId="+st.PageID, "", 200)
	body := func(fields string) string { return `{"pageId":"` + st.PageID + `",` + fields + `}` }
	click := body(`"type":"click","x":315,"y":190`)
	call("/input", click, 409)
	call("/takeover", body(`"enabled":true`), 200)
	call("/input", click, 200)
	call("/input", body(`"type":"type","text":"Roundpen 中文测试"`), 200)
	call("/input", body(`"type":"key","key":"Enter"`), 200)
	call("/takeover", body(`"enabled":false`), 200)
	call("/input", click, 409)
	if title, err := session.Engine.Title(t.Context()); err != nil || title != "Roundpen 中文测试" {
		t.Fatalf("page did not receive submitted text, title=%q err=%v", title, err)
	}
}
