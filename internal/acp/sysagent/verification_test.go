package sysagent

import (
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
)

func newTestCheck(t *testing.T) *deliveryCheck {
	t.Helper()
	reg := tools.NewRegistry()
	reg.Register(tools.Tool{Name: "Bash"})
	return New(Deps{Tools: reg, Cwd: "/workspace/app", ProjectKey: "PRJ-1"}).newDeliveryCheck(t.Context())
}

func TestDeliveryChecksLatestEditsAndJobIdentity(t *testing.T) {
	v := newTestCheck(t)
	step := func(want string, r toolCallRec) {
		t.Helper()
		v.observe([]toolCallRec{r})
		got := v.gap()
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Fatalf("after %s got %q want %q", r.name, got, want)
		}
	}
	edit := toolCallRec{name: "Edit", args: `{"file_path":"main.go"}`}
	step("", toolCallRec{name: "Write", args: edit.args, failed: true})
	step("", toolCallRec{name: "Bash", args: `{"command":"ls"}`, result: `{"exitCode":0}`})
	step("relevant test", edit)
	step("relevant test", toolCallRec{name: "Read", args: edit.args})
	step("relevant test", toolCallRec{name: "Bash", args: `{"command":"git status"}`, result: `{"exitCode":0}`})
	start := toolCallRec{name: "Bash", args: `{"command":"go test ./..."}`, result: `{"id":"A","status":"running"}`}
	step("BashOutput", start)
	step("BashOutput", toolCallRec{name: "BashOutput", args: `{"bash_id":"B"}`, result: `{"id":"B","exitCode":0}`})
	step("relevant test", edit)
	step("relevant test", toolCallRec{name: "BashOutput", args: `{"bash_id":"A"}`, result: `{"id":"A","exitCode":0}`})
	step("BashOutput", start)
	step("BashOutput", toolCallRec{name: "BashOutput", args: `{"bash_id":"A"}`, result: `{"id":"A","status":"running"}`})
	step("last test", toolCallRec{name: "BashOutput", args: `{"bash_id":"A"}`, result: `{"id":"A","status":"exited","exitCode":1}`})
	step("last test", toolCallRec{name: "Bash", args: `{"command":"go build ./..."}`, result: `{"exitCode":0}`})
	step("last test", edit)
	step("last test", toolCallRec{name: "Bash", args: `{"command":"go test ./..."}`, result: `{"exitCode":0}`, failed: true})
	step("BashOutput", start)
	step("", toolCallRec{name: "BashOutput", args: `{"bash_id":"A"}`, result: `{"id":"A","status":"exited","exitCode":0}`})
}

func TestDeliveryUIAndOutputs(t *testing.T) {
	v := newTestCheck(t)
	v.observe([]toolCallRec{
		{name: "ApplyPatch", args: `{"edits":[{"file_path":"app.tsx"},{"file_path":"x.go"}]}`},
		{name: "Bash", args: `{"command":"npm run build"}`, result: `{"exitCode":0}`},
	})
	if !v.refreshBuild || !strings.Contains(v.gap(), "UI") {
		t.Fatal(v.gap())
	}
	v.observe([]toolCallRec{
		{name: "GetProjectHosting", result: `{"projectKey":"PRJ-1","assetCheck":{"ok":false}}`},
		{name: "GetProjectHosting", result: `{"projectKey":"PRJ-2","assetCheck":{"ok":true}}`},
		{name: "Bash", args: `{"command":"npx playwright test"}`, result: `{"exitCode":0}`},
	})
	if !strings.Contains(v.gap(), "asset") {
		t.Fatal(v.gap())
	}
	v.observe([]toolCallRec{{name: "GetProjectHosting", result: `{"projectKey":"PRJ-1","assetCheck":{"ok":true}}`}})
	if v.gap() != "" {
		t.Fatal(v.gap())
	}
	v = newTestCheck(t)
	v.outputDir = "outputs/run"
	v.observe([]toolCallRec{
		{name: "Write", args: `{"file_path":"/workspace/outputs/run/result.csv"}`},
		{name: "GetRunOutputs", result: `{"outputs":[{"name":"other.csv","bytes":23,"downloadPath":"/file"}]}`},
	})
	if !strings.Contains(v.gap(), "GetRunOutputs") {
		t.Fatal(v.gap())
	}
	v.observe([]toolCallRec{{name: "GetRunOutputs", result: `{"outputs":[{"name":"result.csv","bytes":23,"downloadPath":"/file"}]}`}})
	if v.gap() == "" {
		t.Fatal("file presence does not verify content")
	}
	v.observe([]toolCallRec{{name: "Read", args: `{"file_path":"/workspace/outputs/run/result.csv"}`}})
	if v.gap() != "" {
		t.Fatal(v.gap())
	}
}

func TestCompletionChecksPlanAfterVerification(t *testing.T) {
	v := newTestCheck(t)
	plan := toolCallRec{name: "UpdatePlan", args: `{"steps":[{"content":"test","status":"in_progress"}]}`}
	v.observe([]toolCallRec{plan})
	if v.gap() != "" {
		t.Fatal("planning alone must not trigger execution")
	}
	v.observe([]toolCallRec{
		{name: "Bash", args: `{"command":"./generate","purpose":"change"}`, result: `{"exitCode":0}`},
		{name: "Bash", args: `{"command":"./check","purpose":"test"}`, result: `{"exitCode":0}`},
	})
	if v.gap() != planGap {
		t.Fatal(v.gap())
	}
	plan.args = `{"steps":[{"content":"test","status":"completed"}]}`
	v.observe([]toolCallRec{plan})
	if v.gap() != "" {
		t.Fatal(v.gap())
	}
}

func TestVerificationScope(t *testing.T) {
	for _, tc := range []struct {
		profile, run string
		plan, checks bool
	}{
		{"", "", true, true}, {ProfileImplementer, "", true, true}, {ProfileTester, "", true, true},
		{ProfileReviewer, "", true, false}, {ProfileCoordinator, "", true, false},
		{"browser-inspect", "", false, false}, {"", "routine", false, false},
	} {
		reg := tools.NewRegistry()
		tools.RegisterSession(reg, tools.SessionSurface{Agent: &tools.AgentBinder{}, API: &tools.RoundpenHTTP{}, Profile: tc.profile, RunKey: tc.run})
		a := New(Deps{Tools: reg, Profile: tc.profile})
		prompt := a.buildPromptMessages(t.Context(), "request", false)[0].Content
		if (a.newDeliveryCheck(t.Context()) != nil) != tc.checks || strings.Contains(prompt, VerificationGuide) != tc.checks || strings.Contains(prompt, planGuide) != tc.plan {
			t.Errorf("incorrect guidance for %+v", tc)
		}
	}
}

func TestQuietCheckOnlyExemptsTrackedJob(t *testing.T) {
	v := newTestCheck(t)
	now := time.Now()
	poll := []toolCallRec{{name: "BashOutput", args: `{"bash_id":"A"}`, result: `{"id":"A","status":"running","output":""}`}}
	if v.waiting(poll, now) {
		t.Fatal("unrelated job")
	}
	v.jobs["A"] = "test"
	if !v.waiting(poll, now) || !v.waiting(poll, now.Add(time.Minute)) || v.waiting(poll, now.Add(3*time.Minute)) {
		t.Fatal("quiet test window")
	}
	if v.waiting([]toolCallRec{{name: "Bash", result: poll[0].result}}, now) {
		t.Fatal("could suppress repeated command")
	}
}

func TestBrowserTestPreviewLatestBuild(t *testing.T) {
	v := newTestCheck(t)
	v.canTestPreview = true
	v.edit("dist/index.html")
	test := func(result string, fail bool) {
		v.observe([]toolCallRec{{name: "browser_test_preview", result: result, failed: fail}})
	}
	needs := func(want bool) {
		t.Helper()
		if got := v.gap(); strings.Contains(got, "browser_test_preview") != want || !want && got != "" {
			t.Fatal(got)
		}
	}
	test(`{"ok":true,"width":390,"assertions":1,"interactions":1}`, false)
	needs(true)
	test(`{"ok":false,"width":390}`, true)
	test(`{"ok":true,"width":1280,"assertions":1}`, false)
	needs(true)
	test(`{"ok":true,"width":390,"assertions":2,"interactions":2,"verifiedInteraction":true}`, false)
	v.edit("/workspace/tmp/test.mjs")
	needs(false)
	v.edit("dist/app.js")
	needs(true)
}
