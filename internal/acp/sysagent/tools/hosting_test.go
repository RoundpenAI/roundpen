package tools_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
	"github.com/RoundpenAI/roundpen/internal/toolgw"
	"github.com/google/uuid"
)

func TestProjectHostingAndReleaseChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/PRJ-2/hosting" || r.Method != "GET" || r.Header.Get("X-API-Key") != "owner" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.Error(w, "unexpected", 400)
			return
		}
		w.Write([]byte(`{"projectKey":"PRJ-2","repoPath":"repos/site","directory":"dist","previewPath":"/app/roundpen/v1/projects/PRJ-2/preview","script":true,"variables":[{"name":"SITE_HOST","required":true},{"name":"SITE_PORT","required":false}],"tools":["ssh"]}`))
	}))
	defer srv.Close()
	slot := &stubAgentSlots{id: "s"}
	bin := &stubExec{res: &sandbox.ExecResult{Stdout: []byte("1011")}}
	reg := tools.NewRegistry()
	tools.RegisterSession(reg, tools.SessionSurface{API: &tools.RoundpenHTTP{BaseURL: srv.URL}, ProjectKey: "PRJ-2", Agent: &tools.AgentBinder{Slots: slot, Exec: bin, ProjectTools: true}})
	actor := tools.Actor{Username: "owner", APIKey: "owner"}
	call := func(name, params string) (string, error) {
		return reg.Call(t.Context(), actor, name, json.RawMessage(params))
	}
	out, err := call("GetProjectHosting", "{}")
	if err != nil || !strings.Contains(out, "/app/roundpen/v1/projects/PRJ-2/preview") || slot.calls > 0 {
		t.Fatal(out, err)
	}
	if _, err = call("GetProjectHosting", `{"projectKey":"../PRJ-2"}`); err == nil {
		t.Fatal("accepted traversal")
	}
	blocked := toolgw.New(reg).Invoke(t.Context(), toolgw.Call{Name: "CheckProjectRelease", Actor: actor, Policy: &policy.Profile{}})
	if blocked.Decision != toolgw.DecisionDeny || slot.calls > 0 {
		t.Fatal("shell policy not applied", blocked)
	}
	out, err = call("CheckProjectRelease", "{}")
	if err != nil || !strings.Contains(out, `"SITE_PORT":false`) || !strings.Contains(out, `"deploymentStatus":"unknown"`) || bin.workdir != "/workspace/repos/site" || slot.calls != 1 {
		t.Fatal(out, err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("echo should-not-execute; exit 1"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin.cmd[0], bin.cmd[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"SITE_HOST=do-not-print", "PATH=/usr/bin:/bin"}
	raw, err := cmd.CombinedOutput()
	if err != nil || string(raw) != "1011" {
		t.Fatalf("probe result %q %v", raw, err)
	}
	bin.res.Stdout = []byte("unexpected text")
	if out, err = call("CheckProjectRelease", "{}"); err == nil || strings.Contains(out+err.Error(), "unexpected text") {
		t.Fatal("raw probe data returned")
	}
}

func TestReleaseToolScope(t *testing.T) {
	for _, tc := range []struct {
		profile, run       string
		read, check, files bool
	}{
		{"", "", true, true, true}, {tools.ProfileCoordinator, "", true, false, false},
		{tools.ProfileImplementer, "", true, true, true}, {tools.ProfileReviewer, "", false, false, false},
		{"", "scheduled", false, false, false}, {"browser-inspect", "", false, false, false},
	} {
		reg := tools.NewRegistry()
		tools.RegisterSession(reg, tools.SessionSurface{API: &tools.RoundpenHTTP{}, Agent: &tools.AgentBinder{}, Profile: tc.profile, RunKey: tc.run})
		for name, want := range map[string]bool{"GetProjectHosting": tc.read, "CheckProjectRelease": tc.check, "GetRunOutputs": tc.files} {
			if tool, ok := reg.Get(name); ok != want || tool.Mutating {
				t.Fatalf("%+v %s", tc, name)
			}
		}
	}
}

func TestOutputRunIsServerBound(t *testing.T) {
	id := uuid.NewString()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runs/"+id+"/outputs" || r.Method != "GET" {
			t.Error("wrong Run", r.URL)
		}
		w.Write([]byte(`{"outputs":[]}`))
	}))
	defer srv.Close()
	reg := tools.NewRegistry()
	tools.RegisterSession(reg, tools.SessionSurface{API: &tools.RoundpenHTTP{BaseURL: srv.URL}})
	call := func(ctx context.Context) error {
		_, err := reg.Call(ctx, tools.Actor{}, "GetRunOutputs", json.RawMessage(`{"runID":"other"}`))
		return err
	}
	if call(tools.WithOutputRun(t.Context(), "../other")) == nil {
		t.Fatal("missing binding accepted")
	}
	ctx := tools.WithOutputRun(t.Context(), id)
	if tools.OutputDirectory(ctx) != "outputs/"+id || call(ctx) != nil {
		t.Fatal("missing output directory")
	}
}

func TestBoundPreviewCheck(t *testing.T) {
	for _, tc := range []struct {
		profile, key, run string
		want              bool
	}{
		{"", "PRJ-5", "", true}, {tools.ProfileTester, "PRJ-5", "", true}, {tools.ProfileImplementer, "PRJ-5", "", true},
		{"", "", "", false}, {"", "PRJ-5", "scheduled", false}, {tools.ProfileReviewer, "PRJ-5", "", false}, {tools.ProfileCoordinator, "PRJ-5", "", false},
	} {
		reg := tools.NewRegistry()
		tools.RegisterSession(reg, tools.SessionSurface{API: &tools.RoundpenHTTP{}, Agent: &tools.AgentBinder{}, Browser: &tools.BrowserBinder{}, ProjectKey: tc.key, RunKey: tc.run, Profile: tc.profile})
		if _, ok := reg.Get("browser_test_preview"); ok != tc.want {
			t.Fatalf("%+v", tc)
		}
		if _, ok := reg.Get("GetProjectHosting"); tc.want && !ok {
			t.Fatalf("missing hosting for %+v", tc)
		}
	}
	got := string(tools.BrowserInputForDisplay("browser_test_preview", json.RawMessage(`{"steps":[{"action":"fill","selector":"#secret","value":"secret"}]}`)))
	if !strings.Contains(got, "fill") || strings.Contains(got, "secret") {
		t.Fatal(got)
	}
}
