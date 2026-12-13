// Package local implements WorkspaceFS on the local filesystem.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/workspace"
)

// FS stores each sandbox under Root/sandboxes/{id}/ with sibling dirs:
//
//	workspace/  → guest /workspace (Files API)
//	home/       → guest /home (HOME)
//
// Legacy Root/workspaces/{id} is still readable for older records.
type FS struct {
	Root string
}

// New returns a local FS rooted at root (typically config.DataRoot).
// Root is cleaned to an absolute path so listings do not depend on process cwd.
func New(root string) *FS {
	abs := root
	if a, err := filepath.Abs(root); err == nil {
		abs = a
	}
	return &FS{Root: abs}
}

func (f *FS) dataRoot(id string, create bool) (*os.Root, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." || strings.ContainsAny(id, "/\\\x00") {
		return nil, fmt.Errorf("invalid workspace id")
	}
	if create {
		if err := os.MkdirAll(f.Root, 0o755); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(f.Root)
}

// Control-plane directories are never links, even to siblings. Check the
// identity of the opened descriptor so a rename between checks cannot redirect
// access into a different account. Links *within* a workspace use os.Root.
func directory(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("workspace component %q is not a directory", name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := dir.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		dir.Close()
		return nil, fmt.Errorf("workspace directory %q changed", name)
	}
	return dir, nil
}

// openWorkspace pins one workspace, independent of subsequent renames. Keep
// using an existing legacy directory when a persistent instance is replaced.
func (f *FS) openWorkspace(id string, create, ensureHome bool) (*os.Root, string, error) {
	data, err := f.dataRoot(id, create)
	if err != nil {
		return nil, "", err
	}
	defer data.Close()
	open := func(legacy, makeDirs bool) (*os.Root, string, error) {
		parents := []string{"sandboxes", id}
		wsName, homeName := "workspace", "home"
		if legacy {
			parents = []string{"workspaces"}
			wsName, homeName = id, id+".home"
		}
		base := data
		for _, name := range parents {
			dir, err := directory(base, name, makeDirs)
			if err != nil {
				return nil, "", err
			}
			defer dir.Close()
			base = dir
		}
		ws, err := directory(base, wsName, makeDirs)
		if err != nil {
			return nil, "", err
		}
		if ensureHome {
			home, err := directory(base, homeName, true)
			if err != nil {
				ws.Close()
				return nil, "", err
			}
			home.Close()
		}
		return ws, filepath.Join(base.Name(), homeName), nil
	}
	ws, home, err := open(false, false)
	if errors.Is(err, os.ErrNotExist) {
		ws, home, err = open(true, false)
	}
	if create && errors.Is(err, os.ErrNotExist) {
		return open(false, true)
	}
	return ws, home, err
}

func (f *FS) Create(_ context.Context, id string, ephemeral bool) (*workspace.Info, error) {
	ws, home, err := f.openWorkspace(id, true, true)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	return &workspace.Info{ID: id, HostPath: ws.Name(), HomePath: home, Ephemeral: ephemeral}, nil
}

func (f *FS) Get(_ context.Context, id string) (*workspace.Info, error) {
	ws, home, err := f.openWorkspace(id, false, true)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	return &workspace.Info{ID: id, HostPath: ws.Name(), HomePath: home}, nil
}

func (f *FS) Remove(_ context.Context, id string) error {
	data, err := f.dataRoot(id, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer data.Close()
	for _, layout := range []string{"sandboxes", "workspaces"} {
		base, err := directory(data, layout, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		defer base.Close()
		if err := base.RemoveAll(id); err != nil {
			return err
		}
		if layout == "workspaces" {
			return base.RemoveAll(id + ".home")
		}
	}
	return nil
}

func (f *FS) resolve(id, relPath string) (*os.Root, string, error) {
	// The Files API accepts paths relative to /workspace with an optional
	// leading slash. Normalize before checking for traversal and root deletion.
	rel := filepath.Clean(strings.TrimLeft(strings.TrimSpace(relPath), string(filepath.Separator)))
	if !filepath.IsLocal(rel) {
		return nil, "", fmt.Errorf("path escapes workspace")
	}
	ws, _, err := f.openWorkspace(id, false, false)
	return ws, rel, err
}

func (f *FS) Open(_ context.Context, id, relPath string) (io.ReadCloser, error) {
	ws, rel, err := f.resolve(id, relPath)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	return ws.Open(rel)
}

func (f *FS) Write(_ context.Context, id, relPath string, r io.Reader) error {
	ws, rel, err := f.resolve(id, relPath)
	if err != nil {
		return err
	}
	defer ws.Close()
	if err := ws.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	file, err := ws.Create(rel)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, r)
	return errors.Join(err, file.Close())
}

func (f *FS) Stat(_ context.Context, id, relPath string) (os.FileInfo, error) {
	ws, rel, err := f.resolve(id, relPath)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	return ws.Stat(rel)
}

func (f *FS) List(_ context.Context, id, relPath string) ([]workspace.DirEntry, error) {
	ws, rel, err := f.resolve(id, relPath)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	entries, err := fs.ReadDir(ws.FS(), filepath.ToSlash(rel))
	if err != nil {
		return nil, err
	}
	out := make([]workspace.DirEntry, 0, len(entries))
	for _, e := range entries {
		de := workspace.DirEntry{Name: e.Name(), IsDir: e.IsDir()}
		if fi, err := ws.Lstat(filepath.Join(rel, e.Name())); err == nil {
			de.Size = fi.Size()
			de.ModTime = fi.ModTime().UTC()
		}
		out = append(out, de)
	}
	return out, nil
}

func (f *FS) RemovePath(_ context.Context, id, relPath string) error {
	ws, rel, err := f.resolve(id, relPath)
	if err != nil {
		return err
	}
	defer ws.Close()
	if rel == "." {
		return fmt.Errorf("refusing to remove workspace root")
	}
	if _, err := ws.Lstat(rel); err != nil {
		return err
	}
	// RemoveAll unlinks the final symlink without following it.
	return ws.RemoveAll(rel)
}

var _ workspace.FS = (*FS)(nil)
