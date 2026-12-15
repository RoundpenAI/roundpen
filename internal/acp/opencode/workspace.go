package opencode

import (
	"context"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

// Workspace confines ACP file callbacks to this checkout. OpenCode may use
// fs/write_text_file after an edit. Each approval covers its listed paths once.
type Workspace struct {
	sandbox.Manager
	Cwd    string
	mu     sync.Mutex
	writes map[string]bool
}

func (w *Workspace) contains(file string) bool {
	return path.Clean(file) == file && strings.HasPrefix(file, w.Cwd+"/") && !strings.Contains(file, "/.git/") && !strings.Contains(file, "/.roundpen/")
}

func (w *Workspace) ReadFile(ctx context.Context, id, rel string) (io.ReadCloser, error) {
	if !w.contains("/workspace/" + rel) {
		return nil, fs.ErrPermission
	}
	return w.Manager.ReadFile(ctx, id, rel)
}

func (w *Workspace) WriteFile(ctx context.Context, id, rel string, data io.Reader) error {
	file := "/workspace/" + rel
	w.mu.Lock()
	allowed := w.writes[file]
	delete(w.writes, file)
	w.mu.Unlock()
	if !allowed || !w.contains(file) {
		return fs.ErrPermission
	}
	return w.Manager.WriteFile(ctx, id, rel, data)
}

type Ask func(acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)

func (w *Workspace) Confirm(ask Ask) Ask {
	return func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		denied := acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}
		if len(req.ToolCall.Locations) == 0 {
			return denied, nil
		}
		for _, loc := range req.ToolCall.Locations {
			if !w.contains(loc.Path) {
				return denied, nil
			}
		}
		var once acp.PermissionOptionId
		options := make([]acp.PermissionOption, 0, len(req.Options))
		for _, opt := range req.Options {
			switch opt.Kind {
			case acp.PermissionOptionKindAllowOnce:
				once = opt.OptionId
				options = append(options, opt)
			case acp.PermissionOptionKindRejectOnce, acp.PermissionOptionKindRejectAlways:
				options = append(options, opt)
			}
		}
		if once == "" {
			return denied, nil
		}
		req.Options = options
		resp, err := ask(req)
		if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != once {
			return denied, err
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.writes == nil {
			w.writes = make(map[string]bool)
		}
		for _, loc := range req.ToolCall.Locations {
			w.writes[loc.Path] = true
		}
		return resp, nil
	}
}
