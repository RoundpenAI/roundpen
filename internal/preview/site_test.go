package preview

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteIsolation(t *testing.T) {
	dir := t.TempDir()
	write := func(path, data string) {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", `<html><head></head><script src="/assets/main.js"></script></html>`)
	write(".env.json", "secret")
	write("readme.md", "text")
	write("engine.wasm", "wasm")
	if err := os.Symlink("../other.json", filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	sites := new(Sites)
	mux := http.NewServeMux()
	(&Handler{}).Mount(mux)
	sites.Mount(mux)
	issue := func() string {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		token, err := sites.Issue(root, "one", "demo", true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sites.RevokeProject("one", "demo") })
		return token
	}
	a, b := issue(), issue()
	get := func(token, method, path, body string, status int) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/p/site/"+token+"/"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d, want %d", method, path, w.Code, status)
		}
		return w
	}
	get("missing", "GET", "", "", 404)
	w := get(a, "GET", "", "", 200)
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox allow-scripts;") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(w.Body.String(), `"./assets/main.js"`) {
		t.Fatalf("unsafe or broken preview: %s", csp)
	}
	for _, name := range []string{".env.json", "readme.md", "link.json", ".git/config", "assets/%2e%2e/index.html", "_data/.bad"} {
		get(a, "GET", name, "", 404)
	}
	if got := get(a, "GET", "engine.wasm", "", 200).Header().Get("Content-Type"); got != "application/wasm" {
		t.Fatalf("mime: %q", got)
	}
	get(a, "PUT", "index.html", "no", 405)
	get(a, "PUT", "_data/score", "bad", 400)
	get(a, "PUT", "_data/score", strings.Repeat("x", 8193), 413)
	get(a, "PUT", "_data/score", "42", 204)
	if get(a, "GET", "_data/score", "", 200).Body.String() != "42" {
		t.Fatal("score")
	}
	get(b, "GET", "_data/score", "", 404)
	sites.live[a].expires = time.Now().Add(-time.Second)
	get(a, "GET", "", "", 404)
	get(a, "GET", "_data/score", "", 404)
}

func TestProjectPreviewReuseAndIsolation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.html")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	var sites Sites
	issue := func(owner, project string, shared bool) (string, error) {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		token, err := sites.Issue(root, owner, project, shared)
		if err != nil {
			root.Close()
		}
		return token, err
	}
	open := func(owner, project string, shared bool) string {
		key, err := issue(owner, project, shared)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sites.RevokeProject(owner, project) })
		return key
	}
	a := open("a", "one", false)
	expires := sites.live[a].expires
	for i := 0; i < 300; i++ {
		key, err := issue("a", "one", false)
		if err != nil || key != a || !sites.live[key].expires.Equal(expires) {
			t.Fatal("repeat visit renewed or lost the preview", i, err)
		}
	}
	if len(sites.live) != 1 {
		t.Fatal(len(sites.live))
	}
	if err := os.WriteFile(path, []byte("second build"), 0600); err != nil {
		t.Fatal(err)
	}
	if next := open("a", "one", false); next == a || sites.live[a] != nil {
		t.Fatal("stale build")
	}
	other := open("a", "two", false)
	for i := 2; i < maxOwnerSites; i++ {
		open("a", "one", true)
	}
	if _, err := issue("a", "one", true); err != ErrSiteLimit {
		t.Fatal(err)
	}
	b := open("b", "one", false)
	sites.RevokeProject("a", "one")
	if len(sites.live) != 2 || sites.live[b] == nil || sites.live[other] == nil {
		t.Fatal("cross-project or cross-owner revocation")
	}
}
