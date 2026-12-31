package agentapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/preview"
)

type runDelivery struct {
	*agentsession.Run
	Outputs []runOutput `json:"outputs,omitempty"`
}

type runOutput struct {
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	Download string `json:"downloadPath"`
	Media    string `json:"media,omitempty"`
	Inline   string `json:"inlinePath,omitempty"`
	Preview  string `json:"previewPath,omitempty"`
}

// Outputs are opt-in by location. Never sweep the whole workspace, guess
// from shell transcripts, or attach another concurrent Run's deliverables.
func (h *Handler) outputRoot(ctx context.Context, owner string, run *agentsession.Run) (*os.Root, error) {
	if h.Workspace == nil || uuid.Validate(run.ID) != nil || run.ReviewOf != "" ||
		(run.Status != "running" && run.Status != "finished" && run.Status != "review" && run.Status != "approval") {
		return nil, fs.ErrNotExist
	}
	base, err := h.Workspace(ctx, owner)
	if err != nil || base == "" {
		return nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{"outputs", run.ID} {
		st, err := root.Lstat(part)
		if err != nil || !st.IsDir() {
			root.Close()
			return nil, fs.ErrNotExist
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		pinned, err := next.Stat(".")
		if err != nil || !os.SameFile(pinned, st) {
			next.Close()
			return nil, fs.ErrNotExist
		}
		root = next
	}
	return root, nil
}

func openOutput(root *os.Root, run *agentsession.Run, name string) (*os.File, os.FileInfo, error) {
	if !fs.ValidPath(name) || !utf8.ValidString(name) || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "/\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, nil, fs.ErrNotExist
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".pem", ".key", ".p12", ".pfx", ".env", ".part", ".tmp", ".crdownload":
		return nil, nil, fs.ErrNotExist
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.ModTime().Before(run.StartedAt) ||
		(run.FinishedAt != nil && st.ModTime().After(*run.FinishedAt)) {
		return nil, nil, fs.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || !actual.ModTime().Equal(st.ModTime()) || st.Size() != actual.Size() {
		f.Close()
		return nil, nil, fs.ErrNotExist
	}
	return f, st, nil
}

func outputType(f *os.File, st os.FileInfo) string {
	var head [512]byte
	n, err := f.ReadAt(head[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	ct := http.DetectContentType(head[:n])
	if st.Name() == "index.html" && st.Size() <= preview.MaxHTMLBytes && strings.HasPrefix(ct, "text/html") {
		return "text/html; charset=utf-8"
	}
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "video/mp4", "video/webm", "audio/mpeg", "audio/wave", "audio/ogg":
		return ct
	}
	return ""
}

func outputVersion(st os.FileInfo) string {
	return fmt.Sprintf("%x-%x", st.ModTime().UnixNano(), st.Size())
}

func (h *Handler) outputs(ctx context.Context, owner string, run *agentsession.Run) []runOutput {
	root, err := h.outputRoot(ctx, owner, run)
	if err != nil {
		return nil
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return nil
	}
	defer d.Close()
	entries, _ := d.ReadDir(128)
	var files []runOutput
	for _, entry := range entries {
		if ctx.Err() != nil || len(files) == 32 {
			break
		}
		name := entry.Name()
		f, st, err := openOutput(root, run, name)
		if err != nil {
			continue
		}
		ct := outputType(f, st)
		f.Close()
		link := httpx.ConsolePath("/v1/runs/"+run.ID+"/outputs/"+url.PathEscape(name)) + "?v=" + outputVersion(st)
		item := runOutput{Name: name, Bytes: st.Size(), Download: link}
		if strings.HasPrefix(ct, "text/html") {
			item.Preview = link + "&preview=1"
		} else if ct != "" {
			item.Media, _, _ = strings.Cut(ct, "/")
			item.Inline = link + "&inline=1"
		}
		files = append(files, item)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files
}

func (h *Handler) runOutputs(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, r, err)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		httpx.WriteJSON(w, 200, map[string]any{"outputs": h.outputs(r.Context(), owner, run)})
		return
	}
	root, err := h.outputRoot(r.Context(), owner, run)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, st, err := openOutput(root, run, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if r.URL.Query().Get("v") != outputVersion(st) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	ct := outputType(f, st)
	if strings.HasPrefix(ct, "text/html") && r.URL.Query().Get("preview") == "1" {
		// Only explicitly opened, self-contained pages. Do not grant a
		// document console-origin privileges or access to adjacent files.
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", ct)
	} else if ct != "" && !strings.HasPrefix(ct, "text/html") && r.URL.Query().Get("inline") == "1" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}
