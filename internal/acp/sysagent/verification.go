package sysagent

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/browser"
)

// A turn's checks must come from real tool results after its last edit. This
// state is never reconstructed from old messages or the model's own report.
// It can request a correction, never run a command or confer permission.
type deliveryCheck struct {
	cwd, outputDir, project                     string
	openPlan                                    bool
	changed, code, ui                           bool
	checked, exercised, interacted              bool
	canTestPreview, testedPreview               bool
	failedWidths                                map[int]bool
	previewFailed, outputsPending, refreshBuild bool
	written, outputs                            map[string]bool
	failed                                      map[string]bool
	jobs                                        map[string]string
	quietSince                                  time.Time
}

func (a *Agent) newDeliveryCheck(ctx context.Context) *deliveryCheck {
	if _, ok := a.deps.Tools.Get("Bash"); !ok || a.deps.Profile == ProfileReviewer {
		return nil
	}
	cwd := a.deps.Cwd
	if dir, _ := ctx.Value(runShellDirKey{}).(string); dir != "" {
		cwd = dir
	}
	v := &deliveryCheck{cwd: cwd, project: a.deps.ProjectKey, failed: map[string]bool{},
		jobs: map[string]string{}, written: map[string]bool{}, outputs: map[string]bool{}}
	_, v.canTestPreview = a.deps.Tools.Get("browser_test_preview")
	if _, ok := a.deps.Tools.Get("GetRunOutputs"); ok {
		v.outputDir = tools.OutputDirectory(ctx)
	}
	return v
}

func (v *deliveryCheck) edit(file string) {
	rel, err := tools.ResolveWorkspacePathFrom(v.cwd, file)
	if err == nil && strings.HasPrefix(rel, "tmp/") {
		return // Scratch test scripts do not invalidate a verified build.
	}
	v.changed = true
	v.testedPreview = false
	v.refreshBuild = false
	v.checked, v.exercised, v.interacted = false, false, false
	// A test launched before this edit cannot verify it, even if polled later.
	for id, purpose := range v.jobs {
		if purpose != "change" && purpose != "output" {
			delete(v.jobs, id)
		}
	}
	if file != "" {
		if err == nil {
			v.written[rel] = true
			if v.outputDir != "" && path.Dir(rel) == v.outputDir {
				v.outputs[path.Base(rel)] = true
				v.outputsPending = true
				if path.Base(rel) == "index.html" {
					v.ui = true
				}
				return
			}
		}
	}
	switch strings.ToLower(path.Ext(file)) {
	case ".md", ".txt", ".rst", ".csv":
		return
	case ".html", ".htm", ".tsx", ".jsx", ".css", ".scss", ".vue", ".svelte":
		v.ui = true
	}
	v.code = true
}

// Purpose describes custom commands without changing the command, policy or
// approval key. Common tools also work with older models that omit the hint.
const commandStart = `(?:^|&&|;|\n)\s*`
const runner = `(?:npm|pnpm|yarn|bun|go|cargo|make|dotnet|gradle|mvn)\s+(?:run\s+)?`

var (
	editShell  = regexp.MustCompile(commandStart + `(?:(?:sed|perl) -[a-z]*i\b|(?:cat|printf|echo)\s+[^\n]*>\s*[^&\s]|tee\s+)`)
	testShell  = regexp.MustCompile(commandStart + `(?:` + runner + `test|(?:npx\s+)?(?:vitest|jest|playwright test)|pytest|python3? -m (?:pytest|unittest)|node --test)\b`)
	buildShell = regexp.MustCompile(commandStart + runner + `build\b`)
	checkShell = regexp.MustCompile(commandStart + `(?:` + runner + `(?:lint|check|typecheck)|(?:npx )?tsc|node --check|go vet|git diff --check)\b`)
)

func shellPurpose(command, purpose string) string {
	switch purpose {
	case "change", "test", "build", "check":
		return purpose
	}
	switch {
	case editShell.MatchString(command):
		return "change"
	case testShell.MatchString(command):
		return "test"
	case buildShell.MatchString(command):
		return "build"
	case checkShell.MatchString(command):
		return "check"
	}
	return ""
}

func verificationWarning(request string) string {
	for _, ch := range request {
		if unicode.Is(unicode.Han, ch) {
			return "> **验证未完成**　本轮缺少通过验证的记录，以下结果仍需核实。\n\n"
		}
	}
	return "> **Verification incomplete** — the latest result has not been confirmed.\n\n"
}

func (v *deliveryCheck) shell(r toolCallRec) {
	var in struct {
		Command, Purpose string
		ID               string `json:"bash_id"`
	}
	var out struct {
		ID, Status string
		Exit       *int `json:"exitCode"`
	}
	if json.Unmarshal([]byte(r.args), &in) != nil {
		return
	}
	_ = json.Unmarshal([]byte(r.result), &out)
	purpose := shellPurpose(in.Command, in.Purpose)
	if r.name == "BashOutput" {
		purpose = v.jobs[in.ID]
		if out.ID != in.ID || out.Status == "running" {
			return
		}
		delete(v.jobs, in.ID)
	} else if v.outputDir != "" && strings.Contains(in.Command, v.outputDir+"/") && purpose == "change" {
		purpose = "output"
	}
	if purpose == "" {
		return
	}
	if !r.failed && out.Status == "running" && out.ID != "" {
		v.jobs[out.ID] = purpose
		return
	}
	success := !r.failed && out.Exit != nil && *out.Exit == 0
	if purpose == "change" || purpose == "output" {
		if success {
			v.edit("")
			if purpose == "output" {
				v.outputsPending = true
			}
		}
		return
	}
	if !v.changed {
		return
	}
	if !success {
		v.failed[purpose] = true
		return
	}
	delete(v.failed, purpose)
	v.checked = true
	if purpose == "build" {
		v.refreshBuild = true
	}
	if purpose == "test" {
		v.exercised = true
	}
}

func (v *deliveryCheck) observe(calls []toolCallRec) {
	if v == nil {
		return
	}
	type fileArg struct {
		File string `json:"file_path"`
	}
	for _, r := range calls {
		if r.name == "Bash" || r.name == "BashOutput" {
			v.shell(r)
			continue
		}
		if r.name == "browser_test_preview" {
			var report browser.PreviewReport
			if json.Unmarshal([]byte(r.result), &report) != nil || report.Width == 0 {
				continue
			}
			if r.failed || !report.OK {
				if v.failedWidths == nil {
					v.failedWidths = map[int]bool{}
				}
				v.failedWidths[report.Width] = true
			} else if report.Assertions > 0 && (report.Interactions == 0 || report.VerifiedInteraction) {
				delete(v.failedWidths, report.Width)
				v.testedPreview, v.checked, v.exercised = true, true, true
			}
			continue
		}
		if r.failed {
			continue
		}
		switch r.name {
		case "UpdatePlan":
			var in struct{ Steps []struct{ Status string } }
			if json.Unmarshal([]byte(r.args), &in) == nil {
				v.openPlan = false
				for _, step := range in.Steps {
					if step.Status != "completed" {
						v.openPlan = true
						break
					}
				}
			}
		case "Write", "Edit", "ApplyPatch", "Read", "ReadImage":
			var in struct {
				fileArg
				Edits []fileArg
			}
			if json.Unmarshal([]byte(r.args), &in) != nil {
				continue
			}
			switch r.name {
			case "ApplyPatch":
				for _, edit := range in.Edits {
					v.edit(edit.File)
				}
			case "Read", "ReadImage":
				if rel, err := tools.ResolveWorkspacePathFrom(v.cwd, in.File); err == nil {
					delete(v.written, rel)
				}
			default:
				v.edit(in.File)
			}
		case "GetRunOutputs":
			var out struct {
				Outputs []struct {
					Name, DownloadPath string
					Bytes              int64
				}
			}
			if (!v.outputsPending && len(v.outputs) == 0) || json.Unmarshal([]byte(r.result), &out) != nil {
				continue
			}
			found := map[string]bool{}
			for _, file := range out.Outputs {
				if file.Bytes > 0 && file.DownloadPath != "" {
					found[file.Name] = true
				}
			}
			v.outputsPending = len(found) == 0
			for name := range v.outputs {
				if !found[name] {
					v.outputsPending = true
					break
				}
			}
		case "GetProjectHosting":
			var out struct {
				ProjectKey string
				AssetCheck *struct{ OK bool }
			}
			if v.changed && json.Unmarshal([]byte(r.result), &out) == nil && (v.project == "" || out.ProjectKey == v.project) && out.AssetCheck != nil {
				v.refreshBuild = false
				v.previewFailed = !out.AssetCheck.OK
			}
		case "browser_click", "browser_type", "browser_press":
			v.interacted = true
		case "browser_snapshot":
			if v.interacted && v.ui {
				v.checked, v.exercised = true, true
			}
		}
	}
}

// Allow quiet, still-running checks time to produce output before the usual
// repeated-action detector takes over. Never exempt arbitrary shell commands.
func (v *deliveryCheck) waiting(calls []toolCallRec, now time.Time) bool {
	if v == nil {
		return false
	}
	var job struct{ ID, Status, Output string }
	if len(calls) != 1 || calls[0].name != "BashOutput" || calls[0].failed ||
		json.Unmarshal([]byte(calls[0].result), &job) != nil || v.jobs[job.ID] == "" || job.Status != "running" || job.Output != "" {
		v.quietSince = time.Time{}
		return false
	}
	if v.quietSince.IsZero() {
		v.quietSince = now
	}
	return now.Sub(v.quietSince) < 2*time.Minute
}

const planGap = "Your execution checklist has unfinished steps. Complete the remaining authorized work and update the plan. Leave genuine blockers open and explain them."

func (v *deliveryCheck) gap() string {
	if v == nil {
		return ""
	}
	if len(v.jobs) != 0 {
		return "Poll the outstanding job with BashOutput until it exits, and inspect its exit code."
	}
	if !v.changed {
		return ""
	}
	if v.outputsPending {
		return "Check the actual files with GetRunOutputs. Repair missing or empty deliverables."
	}
	if v.previewFailed {
		return "Resolve the reported preview asset failures and refresh GetProjectHosting."
	}
	if len(v.failedWidths) > 0 || v.canTestPreview && v.ui && !v.testedPreview {
		return "Check the latest web build with GetProjectHosting and browser_test_preview. Assert visible content for static pages and verify expected state after interactions for controls. Retest failed widths. Respect opt-outs and report real blockers."
	}
	for _, kind := range []string{"test", "build", "check"} {
		if v.failed[kind] {
			return "The last " + kind + " did not succeed. Inspect the result, fix what you can, then rerun that check."
		}
	}
	if v.ui && !v.exercised {
		return "Exercise the changed UI with a focused browser or project test (Bash purpose=test) after the last edit. A build alone is insufficient."
	}
	if !v.checked && (v.code || len(v.written) > 0) {
		return "Run a relevant test or a focused check on the latest changes with Bash (purpose=test or check). Reopen non-code deliverables to inspect them."
	}
	if v.openPlan {
		return planGap
	}
	return ""
}
