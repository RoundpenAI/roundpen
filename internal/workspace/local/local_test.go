package local_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/workspace/local"
)

func TestPathEscapeRejected(t *testing.T) {
	root := t.TempDir()
	fs := local.New(root)
	ctx := context.Background()
	info, err := fs.Create(ctx, "ws1", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(info.HostPath, "ws1") {
		t.Fatalf("host path: %s", info.HostPath)
	}
	_, err = fs.Open(ctx, "ws1", "../etc/passwd")
	if err == nil {
		t.Fatal("expected path escape error")
	}
	if err := fs.Write(ctx, "ws1", "a/b.txt", strings.NewReader("hi")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(info.HostPath, "a", "b.txt")
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "hi" {
		t.Fatalf("file content: %q err=%v", b, err)
	}

	entries, err := fs.List(ctx, "ws1", ".")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "a" && e.IsDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected dir a in %#v", entries)
	}
	entries, err = fs.List(ctx, "ws1", "a")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "b.txt" || entries[0].IsDir {
		t.Fatalf("list a: %#v", entries)
	}
	if err := fs.RemovePath(ctx, "ws1", "a/b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected removed, err=%v", err)
	}
	if err := fs.RemovePath(ctx, "ws1", "."); err == nil {
		t.Fatal("expected refuse root remove")
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := local.New(root)
	ctx := context.Background()
	info, err := fs.Create(ctx, "ws1", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(info.HostPath, "leak")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Open(ctx, "ws1", "leak"); err == nil {
		t.Fatal("expected symlink escape error")
	}
	if _, err := fs.Stat(ctx, "ws1", "leak"); err == nil {
		t.Fatal("expected symlink escape error")
	}
	if err := fs.RemovePath(ctx, "ws1", "leak"); err != nil {
		t.Fatalf("remove symlink: %v", err)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("outside file must remain: %v", err)
	}
}

func TestWorkspaceRejectsRootRemovalAndInvalidIDs(t *testing.T) {
	ctx := t.Context()
	fs := local.New(t.TempDir())
	if _, err := fs.Create(ctx, "keep", false); err != nil {
		t.Fatal(err)
	}
	if err := fs.Write(ctx, "keep", "/marker", strings.NewReader("ok")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"", " ", "/", "///", " ./ ", "/a/..", "sub/../.", "a/b/../..", "/../../"} {
		if err := fs.RemovePath(ctx, "keep", rel); err == nil {
			t.Fatalf("removed root via %q", rel)
		}
	}
	for _, id := range []string{"", ".", "..", "keep/..", "../keep", "/keep", "another/../keep"} {
		if _, err := fs.Get(ctx, id); err == nil {
			t.Errorf("loaded invalid workspace %q", id)
		}
		if err := fs.Remove(ctx, id); err == nil {
			t.Errorf("removed invalid workspace %q", id)
		}
	}
	if _, err := fs.Stat(ctx, "keep", "marker"); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceRejectsLinkedRoots(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	fs := local.New(root)
	if _, err := fs.Create(ctx, "other", false); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(root, "sandboxes", "mine")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Create(ctx, "mine", false); err == nil {
		t.Fatal("followed linked account on create")
	}
	if _, err := fs.List(ctx, "mine", "/"); err == nil {
		t.Fatal("listed another account")
	}
	info, err := fs.Create(ctx, "new", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(info.HostPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("home", info.HostPath); err != nil {
		t.Fatal(err)
	}
	if err := fs.Write(ctx, "new", "marker", strings.NewReader("fail")); err == nil {
		t.Fatal("followed linked workspace root")
	}
}

func TestWorkspaceLinkSwap(t *testing.T) {
	ctx := t.Context()
	fs := local.New(t.TempDir())
	info, err := fs.Create(ctx, "ws", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Write(ctx, "ws", "sub/file", strings.NewReader("inside")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	marker := filepath.Join(outside, "file")
	if err := os.WriteFile(marker, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(info.HostPath, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.List(ctx, "ws", "link"); err == nil {
		t.Fatal("listed outside directory")
	}
	if err := fs.Write(ctx, "ws", "link/sub/file", strings.NewReader("fail")); err == nil {
		t.Fatal("created a directory outside workspace")
	}
	if err := fs.RemovePath(ctx, "ws", "link/file"); err == nil {
		t.Fatal("removed an outside file")
	}
	// Atomically replace an intermediate link while reading and writing.
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 100; i++ {
			target := "sub"
			if i%2 == 0 {
				target = outside
			}
			if err := os.Symlink(target, link+".new"); err != nil {
				done <- err
				return
			}
			if err := os.Rename(link+".new", link); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 100; i++ {
		_ = fs.Write(ctx, "ws", "link/file", strings.NewReader("inside"))
		if f, err := fs.Open(ctx, "ws", "link/file"); err == nil {
			b, err := io.ReadAll(f)
			f.Close()
			if err != nil || string(b) != "inside" {
				t.Errorf("read outside workspace: %q, %v", b, err)
			}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "outside" {
		t.Fatalf("external file changed: %q, %v", b, err)
	}
	if err := fs.Write(ctx, "ws", "link/file", strings.NewReader("safe")); err != nil {
		t.Fatalf("safe relative link failed: %v", err)
	}
}

func TestLegacyWorkspaceReopenedOnCreate(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "workspaces", "user-a")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(legacy, "project")
	if err := os.WriteFile(file, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := local.New(root)
	info, err := fs.Create(t.Context(), "user-a", false)
	if err != nil || info.HostPath != legacy || info.HomePath != legacy+".home" {
		t.Fatalf("legacy paths: %+v, %v", info, err)
	}
	if _, err := fs.Stat(t.Context(), "user-a", "/project"); err != nil {
		t.Fatal(err)
	}
}
