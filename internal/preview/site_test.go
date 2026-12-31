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
		token, err := sites.Issue(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sites.revoke(token) })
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
