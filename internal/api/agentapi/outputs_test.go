package agentapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/google/uuid"
)

func TestOutputIsolation(t *testing.T) {
	now := time.Now()
	run := &agentsession.Run{ID: uuid.NewString(), Status: "finished", StartedAt: now.Add(-time.Minute)}
	base := t.TempDir()
	h := &Handler{Workspace: func(context.Context, string) (string, error) { return base, nil }}
	dir := filepath.Join(base, "outputs", run.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"summary.csv", "secret.pem", ".env", "old.png", "empty", "work.part", "unsafe.jpg"} {
		content := []byte("<html>no inline HTML</html>")
		if name == "empty" {
			content = nil
		}
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(dir, "old.png"), now, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("summary.csv", filepath.Join(dir, "shortcut.csv")); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().Add(time.Second)
	run.FinishedAt = &finished
	files := h.outputs(t.Context(), "user", run)
	if len(files) != 2 || files[0].Name != "summary.csv" || files[1].Name != "unsafe.jpg" || files[1].Inline != "" {
		t.Fatal(files)
	}
	other := *run
	other.ID = uuid.NewString()
	if err := os.Symlink(run.ID, filepath.Join(base, "outputs", other.ID)); err != nil {
		t.Fatal(err)
	}
	if len(h.outputs(t.Context(), "user", &other)) != 0 {
		t.Fatal("followed a Run alias")
	}
	run.Status = "cancelled"
	if len(h.outputs(t.Context(), "user", run)) != 0 {
		t.Fatal("exposed unfinished work")
	}
}

func TestRunOutputs(t *testing.T) {
	r, store := commandTestRunner(t)
	user := r.session.UserID
	run, err := store.BeginRun(t.Context(), r.session, "给我图和视频", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	r.handler.Workspace = func(_ context.Context, owner string) (string, error) {
		if owner != user {
			t.Fatal("unexpected workspace")
		}
		return base, nil
	}
	mux := http.NewServeMux()
	r.handler.mountRuns(mux)
	dir := filepath.Join(base, "outputs", run.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// Make the timestamps explicit on filesystems with coarse mtime resolution.
	media := map[string]string{"复盘 #1.png": "\x89PNG\r\n\x1a\nimage", "demo.mp4": "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isomdata", "index.html": "<html>report</html>"}
	for name, data := range media {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, run.StartedAt, run.StartedAt); err != nil {
			t.Fatal(err)
		}
	}
	get := func(owner, url, rng string, want int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		if owner != "" {
			req = req.WithContext(auth.WithUser(req.Context(), &storage.User{Username: owner}))
		}
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: status %d want %d: %s", url, w.Code, want, w.Body.String())
		}
		return w
	}
	path := "/v1/runs/" + run.ID
	var live struct{ Outputs []runOutput }
	if err := json.Unmarshal(get(user, path+"/outputs", "", 200).Body.Bytes(), &live); err != nil || len(live.Outputs) != 3 {
		t.Fatal(live, err)
	}
	if _, err = store.FinishRun(t.Context(), run.ID, "finished", agentsession.GitResult{}, nil); err != nil {
		t.Fatal(err)
	}
	var detail struct{ Run runDelivery }
	for _, query := range []string{"", "?messages=false"} {
		if err := json.Unmarshal(get(user, path+query, "", 200).Body.Bytes(), &detail); err != nil || len(detail.Run.Outputs) != 3 {
			t.Fatal(detail, err)
		}
	}
	for _, file := range detail.Run.Outputs {
		get("", file.Download, "", 401)
		get("someone-else", file.Download, "", 404)
		w := get(user, file.Download, "", 200)
		if !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") || w.Body.String() != media[file.Name] {
			t.Fatal(file)
		}
		switch file.Name {
		case "demo.mp4":
			if file.Media != "video" || get(user, file.Inline, "bytes=4-7", 206).Body.String() != "ftyp" {
				t.Fatal(file)
			}
		case "index.html":
			if file.Preview == "" {
				t.Fatal("missing standalone preview")
			}
			page := get(user, file.Preview, "", 200)
			csp := page.Header().Get("Content-Security-Policy")
			if !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") || !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "default-src 'none'") {
				t.Fatal(page.Header())
			}
			if file.Inline != "" || !strings.HasPrefix(get(user, file.Download+"&inline=1", "", 200).Header().Get("Content-Disposition"), "attachment") {
				t.Fatal(file)
			}
		default:
			if file.Media != "image" || get(user, file.Inline, "", 200).Header().Get("Content-Type") != "image/png" {
				t.Fatal(file)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, file.Name), []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		get(user, file.Download, "", 404)
	}
}
