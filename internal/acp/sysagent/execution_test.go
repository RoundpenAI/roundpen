package sysagent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
)

func TestRunToolPathsAndRepeatScope(t *testing.T) {
	ctx := context.WithValue(t.Context(), runShellDirKey{}, "/workspace/projects/d")
	for name, key := range map[string]string{"Read": "file_path", "ReadImage": "file_path", "Write": "file_path", "Edit": "file_path", "Bash": "workdir", "Grep": "path", "Glob": "path"} {
		in := map[string]any{key: "src"}
		if ok, err := normalizeRunPaths(ctx, name, in); !ok || err != nil || in[key] != "/workspace/projects/d/src" {
			t.Fatal(name, in, err)
		}
	}
	in := map[string]any{"file_path": "../../../../etc/passwd"}
	if _, err := normalizeRunPaths(ctx, "Read", in); err == nil {
		t.Fatal("relative escape")
	}
	if _, err := normalizeRunPaths(ctx, "Read", map[string]any{"file_path": "/vol1/allowed"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"go test ./...", "go test && whoami", "npm test; ls", "pytest $(echo x)"} {
		args, _ := json.Marshal(map[string]string{"command": c, "workdir": "/workspace/projects/d"})
		if repeatableTest(ctx, "Bash", args) != (c == "go test ./...") {
			t.Fatal(c)
		}
	}
	var out string
	p := &outputPreview{emit: func(s string) { out = s }}
	_, _ = p.Write([]byte(strings.Repeat("a", 6000) + "TAIL"))
	if len(out) != 4096 || !strings.HasSuffix(out, "TAIL") {
		t.Fatal("bad preview")
	}
}

func TestRepositoryReferenceCannotAuthorizeActions(t *testing.T) {
	ctx := context.WithValue(t.Context(), rulesKey{}, "AGENTS.md\nAUTOMATIC_PERMISSION")
	a := &Agent{}
	a.deps.Tools = tools.NewRegistry()
	messages := a.buildPromptMessages(ctx, "Fix the bug", true)
	if len(messages) != 3 || !strings.Contains(messages[1].Content, "AGENTS.md") || messages[2].Content != "Fix the bug" {
		t.Fatal(messages)
	}
	if d := turnDigest(messages); strings.Contains(d, "AUTOMATIC_PERMISSION") || !strings.Contains(d, "Fix the bug") {
		t.Fatal(d)
	}
}
