package opencode

import (
	"context"
	"io"
	"io/fs"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type testFiles struct{ sandbox.Manager }

func (testFiles) WriteFile(context.Context, string, string, io.Reader) error { return nil }

func TestApprovalIsOneFileOnce(t *testing.T) {
	w := Workspace{Manager: testFiles{}, Cwd: "/workspace/repo"}
	write := func(file string) error { return w.WriteFile(t.Context(), "sandbox", file, strings.NewReader("test")) }
	if write("repo/a") != fs.ErrPermission {
		t.Fatal("unapproved write")
	}
	req := acp.RequestPermissionRequest{Options: []acp.PermissionOption{
		{OptionId: "once", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "always", Kind: acp.PermissionOptionKindAllowAlways},
	}}
	asked := 0
	confirm := w.Confirm(func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		asked++
		if len(req.Options) != 1 || req.Options[0].OptionId != "once" {
			t.Fatal("expected one-time option only")
		}
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: "once"}}}, nil
	})
	for _, file := range []string{"/workspace/repo2/a", "/workspace/repo/../a", "/workspace/repo/.git/config", "/workspace/repo/a"} {
		req.ToolCall.Locations = []acp.ToolCallLocation{{Path: file}}
		_, _ = confirm(req)
	}
	if asked != 1 || write("repo/b") != fs.ErrPermission || write("repo/a") != nil || write("repo/a") != fs.ErrPermission {
		t.Fatal("approval scope mismatch")
	}
}

func TestChatDirectoryBlocksWorkspaceCallbacks(t *testing.T) {
	w := &Workspace{Cwd: ChatDirectory()}
	if !isolated(w.Cwd) || isolated(w.Cwd+"/..") || isolated("/tmp/shared") {
		t.Fatal("invalid chat directory")
	}
	if _, err := w.ReadFile(t.Context(), "test", "notes.txt"); err == nil {
		t.Fatal("workspace read in isolated chat")
	}
	if err := w.WriteFile(t.Context(), "test", "notes.txt", nil); err == nil {
		t.Fatal("workspace write in isolated chat")
	}
}
