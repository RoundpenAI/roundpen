package tools_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type conflictingFiles struct {
	memFiles
	reads int
}

func (f *conflictingFiles) ReadFile(ctx context.Context, id, p string) (io.ReadCloser, error) {
	if p == "b.go" {
		f.reads++
		if f.reads == 2 {
			f.data[p] = []byte("human")
		}
	}
	return f.memFiles.ReadFile(ctx, id, p)
}

func TestPatchPreflightAndConcurrentEdit(t *testing.T) {
	f := &conflictingFiles{memFiles: memFiles{data: map[string][]byte{"a.go": []byte("original"), "b.go": []byte("two")}}}
	r := tools.NewRegistry()
	tools.RegisterFiles(r, &tools.AgentBinder{Slots: &stubAgentSlots{id: "s"}, Files: f})
	patch := func(s string) error {
		_, err := r.Call(t.Context(), tools.Actor{Username: "test"}, "ApplyPatch", json.RawMessage(s))
		return err
	}
	if err := patch(`{"edits":[{"file_path":"a.go","old_string":"original","new_string":"bad"},{"file_path":"../escape","create":true,"new_string":"x"}]}`); err == nil || string(f.data["a.go"]) != "original" {
		t.Fatal(err)
	}
	if err := patch(`{"edits":[{"file_path":"a.go","old_string":"original","new_string":"one"},{"file_path":"a.go","old_string":"one","new_string":"ok"},{"file_path":"c.go","create":true,"new_string":"new"}]}`); err != nil || string(f.data["a.go"]) != "ok" || string(f.data["c.go"]) != "new" {
		t.Fatal(err)
	}
	err := patch(`{"edits":[{"file_path":"a.go","old_string":"ok","new_string":"saved"},{"file_path":"b.go","old_string":"two","new_string":"overwritten"}]}`)
	if err == nil || !strings.Contains(err.Error(), "a.go") || string(f.data["b.go"]) != "human" || string(f.data["a.go"]) != "saved" {
		t.Fatal(err)
	}
}

func TestReadBeyondPrefixAndCommandTail(t *testing.T) {
	f := &memFiles{data: map[string][]byte{"big.go": []byte(strings.Repeat("0123456789abcdefghi\n", 6000) + "目标\nlast")}}
	ex := &stubExec{res: &sandbox.ExecResult{ExitCode: 1, Stdout: []byte("begin" + strings.Repeat("中", 40000) + "LAST ERROR")}}
	b := &tools.AgentBinder{Slots: &stubAgentSlots{id: "s"}, Files: f, Exec: ex}
	r := tools.NewRegistry()
	tools.RegisterFiles(r, b)
	tools.RegisterShell(r, b)
	actor := tools.Actor{Username: "test"}
	got, err := r.Call(t.Context(), actor, "Read", json.RawMessage(`{"file_path":"big.go","offset":6001,"limit":1}`))
	if err != nil || !strings.Contains(got, "6001|目标") || !strings.Contains(got, "offset=6002") {
		t.Fatal(got, err)
	}
	got, err = r.Call(t.Context(), actor, "Bash", json.RawMessage(`{"command":"test"}`))
	if err == nil || !utf8.ValidString(got) || !strings.Contains(got, "LAST ERROR") || !strings.Contains(got, "begin") || !strings.Contains(got, "omitted") {
		t.Fatal("missing log boundaries", err)
	}
}

func TestSearchScriptsWithRealShell(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("NEEDLE\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ex := &stubExec{}
	r := tools.NewRegistry()
	tools.RegisterSearch(r, &tools.AgentBinder{Slots: &stubAgentSlots{id: "sb"}, Exec: ex})
	for _, tool := range []string{"Grep", "Glob"} {
		_, err := r.Call(t.Context(), tools.Actor{Username: "test"}, tool, json.RawMessage(map[string]string{"Grep": `{"pattern":"needle","case_insensitive":true,"glob":"*.go"}`, "Glob": `{"pattern":"**/*.go"}`}[tool]))
		if err != nil {
			t.Fatal(err)
		}
		cmd := ex.cmd
		cmd[5] = dir
		for _, fallback := range []bool{false, true} {
			c := exec.CommandContext(t.Context(), cmd[0], cmd[1:]...)
			if fallback {
				bin := t.TempDir()
				for _, name := range []string{"grep", "python3"} {
					path, err := exec.LookPath(name)
					if err != nil {
						t.Skip(err)
					}
					if err = os.Symlink(path, filepath.Join(bin, name)); err != nil {
						t.Fatal(err)
					}
				}
				c.Env = []string{"PATH=" + bin}
			}
			out, err := c.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "a.go") || strings.Contains(string(out), "b.txt") {
				t.Fatalf("%s fallback=%v %s %v", tool, fallback, out, err)
			}
		}
	}
}

func TestWaitingForApprovalDetectsChangedTargets(t *testing.T) {
	r := tools.NewRegistry()
	f := &memFiles{data: map[string][]byte{}}
	tools.RegisterFiles(r, &tools.AgentBinder{Slots: &stubAgentSlots{id: "s"}, Files: f})
	for name, args := range map[string]string{
		"Write":      `{"file_path":"x","content":"ours"}`,
		"Edit":       `{"file_path":"x","old_string":"a","new_string":"b"}`,
		"ApplyPatch": `{"edits":[{"file_path":"a"},{"file_path":"x"}]}`,
	} {
		delete(f.data, "x")
		if name != "Write" {
			f.data["x"] = []byte("a")
		}
		tool, _ := r.Get(name)
		check, err := tool.ApprovalGuard(t.Context(), tools.Actor{Username: "user"}, json.RawMessage(args))
		if err != nil || check(t.Context()) != nil {
			t.Fatal(name, err)
		}
		f.data["x"] = []byte("another edit")
		if check(t.Context()) == nil {
			t.Fatal(name, "accepted stale edit")
		}
	}
}
