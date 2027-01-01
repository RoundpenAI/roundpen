package project

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/RoundpenAI/roundpen/internal/browser"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/toolgw"
	"github.com/RoundpenAI/roundpen/internal/userenv"
)

func TestReleaseInputs(t *testing.T) {
	info := releaseInputs("# ${IGNORED:?}\nport=${SITE_PORT:-22}\nhost=${SITE_HOST:?required}\nurl=${SITE_URL:-private}\nrsync -e ssh")
	if len(info.Variables) != 3 || info.Variables[0].Required || !info.Variables[1].Required || info.Variables[1].Name != "SITE_HOST" || len(info.Tools) != 2 {
		t.Fatal(info)
	}
	dir := t.TempDir()
	if err := os.Symlink(".", filepath.Join(dir, "dist")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("repo"), 0600); err != nil {
		t.Fatal(err)
	}
	repo, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if _, root := inspectHosting(repo); root != nil {
		root.Close()
		t.Fatal("exposed repository root")
	}
}

func TestProjectPreview(t *testing.T) {
	st, asst := newTestStores(t)
	ctx := context.Background()
	user := "project-preview-test"
	insertUser(t, st, user)
	coord, err := asst.Create(ctx, user, assistant.DefaultCoordinatorCreateInput("Demo"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Create(ctx, user, CreateInput{Name: "Demo"}, coord.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, p.RepoPath)
	if err := os.MkdirAll(filepath.Join(repo, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "dist/index.html"), []byte("<head></head>hello world"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy.sh"), []byte("url=${SITE_URL:-private}"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h := Handler{Store: st, Workspace: func(_ context.Context, owner string) (string, error) {
		if owner != user {
			t.Fatal("unexpected workspace")
		}
		return dir, nil
	}}
	h.Mount(mux)
	request := func(method, path, owner string, want int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if owner != "" {
			req = req.WithContext(auth.WithUser(ctx, &storage.User{Username: owner}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("code %d want %d body %s", w.Code, want, w.Body.String())
		}
		return w
	}
	read := func(path, owner string, want int) *httptest.ResponseRecorder {
		return request("GET", path, owner, want)
	}
	base := "/v1/projects/" + p.Key
	httpx.SetUIBase("/app/roundpen")
	t.Cleanup(func() { httpx.SetUIBase("") })
	read(base+"/hosting", "", 401)
	read(base+"/hosting", "other", 404)
	read(base+"/preview", "other", 404)
	read(base+"/preview?check=1", "", 401)
	read(base+"/preview?check=1", "other", 404)
	var check struct{ Document string }
	if err := json.Unmarshal(read(base+"/preview?check=1", user, 200).Body.Bytes(), &check); err != nil ||
		!strings.Contains(check.Document, "const testing=true") || strings.Contains(check.Document, "/p/site/") {
		t.Fatal("missing isolated test document or leaked ticket", err)
	}
	info := read(base+"/hosting", user, 200).Body.String()
	if strings.Contains(info, "private") || !strings.Contains(info, "SITE_URL") {
		t.Fatal(info)
	}
	var host hostingInfo
	if err := json.Unmarshal([]byte(info), &host); err != nil || host.PreviewPath != "/app/roundpen"+base+"/preview" || host.SettingsPath != "/app/roundpen/projects/"+p.Key+"#hosting" || host.ProjectKey != p.Key || host.RepoPath != p.RepoPath || strings.Contains(info, "/p/site/") {
		t.Fatal(info)
	}
	index := filepath.Join(repo, "dist/index.html")
	if host.Assets == nil || !host.Assets.OK {
		t.Fatal("missing build check", info)
	}
	if err := os.WriteFile(index, []byte(`<script src="missing.js"></script>`), 0600); err != nil {
		t.Fatal(err)
	}
	broken := read(base+"/hosting", user, 200).Body.String()
	if !strings.Contains(broken, `"ok":false`) || !strings.Contains(broken, "missing.js") || strings.Contains(broken, "/p/site/") {
		t.Fatal("bad asset check or leaked a launch ticket", broken)
	}
	if err := os.WriteFile(index, []byte("<head></head>hello world"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(index, index+".moved"); err != nil {
		t.Fatal(err)
	}
	if missing := read(base+"/hosting", user, 200).Body.String(); strings.Contains(missing, "previewPath") {
		t.Fatal(missing)
	}
	if err := os.Rename(index+".moved", index); err != nil {
		t.Fatal(err)
	}
	loc, err := read(base+"/preview", user, 302).Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	entry := httptest.NewRequest("GET", base+"/preview", nil).URL.ResolveReference(loc)
	page := read(entry.Path, "", 200)
	if !strings.Contains(page.Body.String(), "hello world") || !strings.Contains(page.Body.String(), "const testing=false") ||
		!strings.Contains(page.Header().Get("Content-Security-Policy"), "form-action 'none'") {
		t.Fatal("missing build")
	}
	if again := read(base+"/preview", user, 302).Header().Get("Location"); again != loc.String() {
		t.Fatal("unstable preview")
	}
	request("POST", base+"/preview", "other", 404)
	share := request("POST", base+"/preview", user, 201)
	var result struct{ Path string }
	if err := json.Unmarshal(share.Body.Bytes(), &result); err != nil || result.Path == entry.Path {
		t.Fatal("missing isolated share", err)
	}
	request("DELETE", base+"/preview", "other", 404)
	read(result.Path, "", 200)
	request("DELETE", base+"/preview", user, 204)
	read(entry.Path, "", 404)
	read(result.Path, "", 404)
	fresh, err := read(base+"/preview", user, 302).Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	freshPath := httptest.NewRequest("GET", base+"/preview", nil).URL.ResolveReference(fresh).Path
	read(freshPath, "", 200)
	t.Run("agent tool", func(t *testing.T) {
		checkAgentPreview(t, mux, user, p.Key)
	})
	request("DELETE", base, user, 204)
	read(freshPath, "", 404)
}

type localCheckSlot struct{}

func (localCheckSlot) EnsureBrowser(context.Context, string) (*userenv.BrowserTarget, error) {
	return &userenv.BrowserTarget{Key: "test-preview", Provider: "host"}, nil
}

func (localCheckSlot) BrowserSourceFor(string) browser.Source {
	return browser.Source{Provider: "host"}
}

func checkAgentPreview(t *testing.T, mux *http.ServeMux, user, key string) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("set CHROME_PATH to test the agent tool with real Chrome")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "fixture" || !strings.HasPrefix(r.URL.Path, "/v1/projects/"+key+"/") {
			http.Error(w, "wrong project or user", 403)
			return
		}
		mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &storage.User{Username: user})))
	}))
	defer server.Close()
	hub := browser.NewHub(t.TempDir(), nil)
	defer hub.Close()
	reg := tools.NewRegistry()
	tools.RegisterSession(reg, tools.SessionSurface{
		ProjectKey: key, API: &tools.RoundpenHTTP{BaseURL: server.URL}, Agent: &tools.AgentBinder{},
		Browser: &tools.BrowserBinder{Slots: localCheckSlot{}, Hub: hub},
	})
	gw := toolgw.New(reg)
	call := toolgw.Call{
		Name: "browser_test_preview", Actor: tools.Actor{Username: user, APIKey: "fixture"},
		Policy: &policy.Profile{NetworkTier: policy.NetworkNone},
		Args:   json.RawMessage(`{"width":390,"steps":[{"action":"text","selector":"body","value":"hello world"}]}`),
	}
	for _, caps := range []policy.Caps{{Browser: true}, {Shell: true}} {
		call.Policy.Capabilities = caps
		if res := gw.Invoke(t.Context(), call); res.Decision != toolgw.DecisionDeny {
			t.Fatal("missing capability did not block test")
		}
	}
	call.Policy.Capabilities = policy.Caps{Browser: true, Shell: true}
	res := gw.Invoke(t.Context(), call)
	var report browser.PreviewReport
	if res.Err != nil || json.Unmarshal([]byte(res.Content), &report) != nil || !report.OK || report.Assertions != 1 || report.Width != 390 {
		t.Fatal(res.Err, res.Content)
	}
}
