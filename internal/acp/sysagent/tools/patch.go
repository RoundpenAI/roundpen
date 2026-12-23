package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"unicode/utf8"
)

type patchEdit struct {
	Path   string  `json:"file_path"`
	Old    string  `json:"old_string"`
	New    *string `json:"new_string"`
	Create bool    `json:"create"`
}

func registerPatch(r *Registry, b *AgentBinder) {
	r.Register(Tool{Name: "ApplyPatch", Mutating: true, ApprovalGuard: b.patchGuard,
		Description: "Preflight up to 32 exact edits across workspace text files, then write each file once. Use unique nonempty old_string with context, or create=true for a missing file. Edits apply in order. Inspect partial failures before retrying.",
		Parameters: objectSchema(map[string]any{"edits": map[string]any{"type": "array", "items": objectSchema(map[string]any{
			"file_path": map[string]any{"type": "string"}, "old_string": map[string]any{"type": "string"}, "new_string": map[string]any{"type": "string"}, "create": map[string]any{"type": "boolean"},
		}, "file_path", "new_string")}}, "edits"),
		Call: b.applyPatch})
}

func (b *AgentBinder) applyPatch(ctx context.Context, actor Actor, args json.RawMessage) (string, error) {
	var in struct {
		Edits []patchEdit `json:"edits"`
	}
	if len(args) > 1<<20 || json.Unmarshal(args, &in) != nil || len(in.Edits) == 0 || len(in.Edits) > 32 {
		return "", fmt.Errorf("expected 1-32 edits within 1 MiB")
	}
	if b.Files == nil {
		return "", fmt.Errorf("workspace files not configured")
	}
	id, err := b.ensureID(ctx, actor)
	if err != nil {
		return "", err
	}
	type version struct {
		text   string
		exists bool
	}
	read := func(p string) (version, error) {
		rc, err := b.Files.ReadFile(ctx, id, p)
		if errors.Is(err, fs.ErrNotExist) {
			return version{}, nil
		}
		if err != nil {
			return version{}, err
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, (2<<20)+1))
		if err != nil {
			return version{}, err
		}
		if len(data) > 2<<20 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
			return version{}, fmt.Errorf("expected UTF-8 text up to 2 MiB: %s", p)
		}
		return version{string(data), true}, nil
	}
	before := map[string]version{}
	after := map[string]string{}
	var paths []string
	size := 0
	for _, edit := range in.Edits {
		p, err := b.resolveRel(edit.Path)
		if err != nil || p == "." || strings.Contains("/"+strings.ToLower(p)+"/", "/.git/") || edit.New == nil || strings.ContainsRune(*edit.New, 0) {
			return "", fmt.Errorf("invalid patch entry for %q", edit.Path)
		}
		if _, ok := before[p]; !ok {
			v, err := read(p)
			if err != nil {
				return "", err
			}
			size += len(v.text)
			if size > 8<<20 {
				return "", fmt.Errorf("split patch into smaller batches")
			}
			paths = append(paths, p)
			before[p] = v
			if edit.Create == v.exists {
				return "", fmt.Errorf("file existence conflict: %s", p)
			}
			after[p] = v.text
		} else if edit.Create {
			return "", fmt.Errorf("duplicate creation: %s", p)
		}
		if edit.Create && edit.Old == "" {
			after[p] = *edit.New
			continue
		}
		if edit.Create || edit.Old == "" || strings.Count(after[p], edit.Old) != 1 {
			return "", fmt.Errorf("expected one exact match in %s; re-read with more context", p)
		}
		after[p] = strings.Replace(after[p], edit.Old, *edit.New, 1)
	}
	// WorkspaceFiles has no cross-file transaction. Recheck immediately before
	// each write and report partial progress instead of overwriting to roll back.
	for i, p := range paths {
		current, err := read(p)
		if err == nil && current != before[p] {
			err = fmt.Errorf("file changed since preflight")
		}
		if err == nil {
			err = b.Files.WriteFile(ctx, id, p, strings.NewReader(after[p]))
		}
		if err != nil {
			return "", fmt.Errorf("written %q; check %q (%w); not attempted %q", paths[:i], p, err, paths[i+1:])
		}
	}
	return fmt.Sprintf("Updated files: %q", paths), nil
}

func (b *AgentBinder) fileGuard(ctx context.Context, actor Actor, args json.RawMessage) (func(context.Context) error, error) {
	var edit patchEdit
	if err := json.Unmarshal(args, &edit); err != nil {
		return nil, err
	}
	return b.guardTargets(ctx, actor, []patchEdit{edit})
}

func (b *AgentBinder) patchGuard(ctx context.Context, actor Actor, args json.RawMessage) (func(context.Context) error, error) {
	var in struct{ Edits []patchEdit }
	if len(args) > 1<<20 || json.Unmarshal(args, &in) != nil || len(in.Edits) == 0 || len(in.Edits) > 32 {
		return nil, fmt.Errorf("expected 1-32 edits within 1 MiB")
	}
	return b.guardTargets(ctx, actor, in.Edits)
}

// Keep only fingerprints across the potentially long permission dialog.
// Missing and empty files are distinct versions.
func (b *AgentBinder) guardTargets(ctx context.Context, actor Actor, edits []patchEdit) (func(context.Context) error, error) {
	if b.Files == nil {
		return nil, fmt.Errorf("workspace files not configured")
	}
	id, err := b.ensureID(ctx, actor)
	if err != nil {
		return nil, err
	}
	fingerprint := func(ctx context.Context, p string) (string, error) {
		rc, err := b.Files.ReadFile(ctx, id, p)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		defer rc.Close()
		h := sha256.New()
		const maxGuardBytes = 64 << 20
		if n, err := io.Copy(h, io.LimitReader(rc, maxGuardBytes+1)); err != nil {
			return "", err
		} else if n > maxGuardBytes {
			return "", fmt.Errorf("file too large for edit approval: %s", p)
		}
		return string(h.Sum(nil)), nil
	}
	versions := make(map[string]string)
	for _, e := range edits {
		p, err := b.resolveRel(e.Path)
		if err != nil || p == "." {
			return nil, fmt.Errorf("invalid workspace path %q", e.Path)
		}
		if _, ok := versions[p]; ok {
			continue
		}
		versions[p], err = fingerprint(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) error {
		for p, want := range versions {
			got, err := fingerprint(ctx, p)
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s changed while waiting for approval; re-read and propose a fresh edit", p)
			}
		}
		return nil
	}, nil
}
