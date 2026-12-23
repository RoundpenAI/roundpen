package tools

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// MaxHostGlobResults caps host directory listings; the tool tells the model to
// narrow the pattern when the cap is hit.
const MaxHostGlobResults = 500

// DirGrantView is one assistant directory grant exposed to tools.
type DirGrantView struct {
	Path string `json:"path"`
	Mode string `json:"mode"` // read | readwrite
}

// HostFiles accesses granted host directories (NAS shares) on the control-plane
// host. Implementations own authorization: each call resolves the actor's
// session assistant and checks its directory grants. Mutations require
// readwrite grants on every path they touch.
type HostFiles interface {
	// OpenHost opens absPath and returns its handle and metadata.
	OpenHost(ctx context.Context, actor Actor, absPath string) (io.ReadCloser, os.FileInfo, error)
	// GlobHost lists at most limit files under rootAbs matching pattern.
	GlobHost(ctx context.Context, actor Actor, rootAbs, pattern string, limit int) ([]string, error)
	// ListGrants returns the session assistant's directory grants (may be empty).
	ListGrants(ctx context.Context, actor Actor) ([]DirGrantView, error)
	// RenameHost renames or moves within grants (os.Rename).
	RenameHost(ctx context.Context, actor Actor, fromAbs, toAbs string) error
	// MoveHost moves a path; falls back to copy+delete across devices.
	MoveHost(ctx context.Context, actor Actor, fromAbs, toAbs string) error
	// CopyHost copies a file or directory tree (skips dot entries).
	CopyHost(ctx context.Context, actor Actor, fromAbs, toAbs string) error
	// PublishHost copies fromAbs (trusted control-plane path, e.g. resolved
	// /workspace) into a readwrite-granted destination. Source is not checked
	// against directory grants.
	PublishHost(ctx context.Context, actor Actor, fromAbs, toAbs string) error
	// MkdirHost creates absPath and parents (MkdirAll).
	MkdirHost(ctx context.Context, actor Actor, absPath string) error
	// DeleteHost removes a file or directory. Non-empty dirs need recursive.
	DeleteHost(ctx context.Context, actor Actor, absPath string, recursive bool) error
}

// hostReservedPrefixes are virtual filesystems that never hold user data.
var hostReservedPrefixes = []string{"/proc", "/sys", "/dev"}

// hostAbsPath reports whether p names a granted-host path (absolute, outside
// /workspace) and returns its cleaned form.
func hostAbsPath(p string) (string, bool, error) {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		return "", false, nil
	}
	if strings.ContainsRune(p, 0) {
		return "", false, fmt.Errorf("path must not contain NUL")
	}
	clean := path.Clean(p)
	if clean == WorkspaceRoot || strings.HasPrefix(clean, WorkspaceRoot+"/") {
		return "", false, nil
	}
	if clean == "/" {
		return "", false, fmt.Errorf("host path must name a file or directory, not /")
	}
	for _, prefix := range hostReservedPrefixes {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return "", false, fmt.Errorf("host path %s is not readable", clean)
		}
	}
	return clean, true, nil
}

func (b *AgentBinder) readHostFile(ctx context.Context, actor Actor, absPath string, offset, limit int) (string, error) {
	if b.Host == nil {
		return "", fmt.Errorf("host directories are not available in this session")
	}
	rc, fi, err := b.Host.OpenHost(ctx, actor, absPath)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	if fi != nil && fi.IsDir() {
		return "", fmt.Errorf("%s is a directory — use Glob with path=%q to list it", absPath, absPath)
	}
	return readPage(rc, absPath, offset, limit)
}

func (b *AgentBinder) globHost(ctx context.Context, actor Actor, rootAbs, pattern string) (string, error) {
	if b.Host == nil {
		return "", fmt.Errorf("host directories are not available in this session")
	}
	matches, err := b.Host.GlobHost(ctx, actor, rootAbs, pattern, MaxHostGlobResults)
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "No files matched.", nil
	}
	out := strings.Join(matches, "\n")
	if len(matches) >= MaxHostGlobResults {
		out += fmt.Sprintf("\n\n[stopped at %d matches; narrow the pattern]", MaxHostGlobResults)
	}
	return truncateRunes(out, maxExecOutput), nil
}

// Limit scanning and response size independently so a later page can reach
// beyond the first 100 KiB. ReadSlice bounds memory even on minified input.
func readPage(src io.Reader, name string, offset, limit int) (string, error) {
	const scanBudget = 64 << 20
	r := bufio.NewReaderSize(io.LimitReader(src, scanBudget+1), 32<<10)
	head, _ := r.Peek(512)
	if mime := sniffImageMIME(head, name); mime != "" {
		return "", fmt.Errorf("%s looks like an image (%s) — use ReadImage with file_path=%q", name, mime, name)
	}
	offset = max(offset, 1)
	var out strings.Builder
	scanned := 0
	for line := 1; ; line++ {
		var part []byte
		clipped := false
		for {
			chunk, err := r.ReadSlice('\n')
			scanned += len(chunk)
			if scanned > scanBudget {
				return "", fmt.Errorf("scan limit reached before line %d; use Grep or a narrower file", line)
			}
			if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
				return "", err
			}
			if line >= offset {
				if len(chunk) > maxReadBytes-len(part) {
					chunk = chunk[:maxReadBytes-len(part)]
					clipped = true
				}
				part = append(part, chunk...)
			}
			if err == io.EOF && len(chunk) == 0 && !clipped && len(part) == 0 {
				if scanned == 0 {
					return "File is empty.", nil
				}
				if out.Len() == 0 {
					return fmt.Sprintf("Offset %d is past the end of the file (%d lines).", offset, line-1), nil
				}
				return strings.TrimSuffix(out.String(), "\n"), nil
			}
			if err != bufio.ErrBufferFull {
				break
			}
		}
		if line < offset {
			continue
		}
		if out.Len() > 0 && out.Len()+len(part)+12 > maxReadBytes {
			return fmt.Sprintf("%s[More lines; next offset=%d]", out.String(), line), nil
		}
		fmt.Fprintf(&out, "%6d|%s", line, strings.TrimSuffix(strings.ToValidUTF8(string(part), "�"), "\n"))
		if clipped {
			out.WriteString(" [long line clipped]")
		}
		out.WriteByte('\n')
		if limit > 0 && line-offset+1 >= limit {
			if _, err := r.Peek(1); err == nil {
				fmt.Fprintf(&out, "[More lines; next offset=%d]", line+1)
			}
			return strings.TrimSuffix(out.String(), "\n"), nil
		}
	}
}
