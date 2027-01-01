package browser

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/preview"
	pw "github.com/mxschmitt/playwright-go"
)

func TestLocalProjectCheck(t *testing.T) {
	bin := os.Getenv("CHROME_PATH")
	if bin == "" {
		t.Skip("set CHROME_PATH to run a local isolated browser")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for name, data := range map[string]string{
		"style.css": "button{color:rgb(3, 44, 38)}",
		"value.js":  "export const key='./_data/acceptance'",
		"app.js": `import { key } from './value.js'
const box=document.querySelector('input'), status=document.querySelector('output')
if (self.origin!=='null'||getComputedStyle(document.querySelector('button')).color!=='rgb(3, 44, 38)') throw Error('isolation or style')
const response=await fetch(key)
if(response.ok)box.value=await response.json()
else if(response.status!==404)throw Error('invalid initial response')
document.querySelector('form').addEventListener('submit',async e=>{
  e.preventDefault()
  if(!box.value.trim()){status.textContent='empty';return}
  const res=await fetch(key,{method:'PUT',body:JSON.stringify(box.value)})
  if(res.ok)status.textContent='saved'
})`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	entry := []byte(`<!doctype html><title>Test</title><link rel="stylesheet" href="./style.css"><form><input><button>save</button></form><output></output><script type="module" src="./app.js"></script>`)
	doc, err := preview.FrameHTML(root, entry, true)
	if err != nil {
		t.Fatal(err)
	}
	driver := &pwDriver{}
	defer driver.stop()
	engine, err := newPlaywrightEngine(t.Context(), driver, pwAttach{LaunchPath: bin})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	report, err := engine.checkProject(t.Context(), doc, 390, []PreviewStep{
		{"click", "button", ""}, {"text", "output", "empty"}, {"fill", "input", "pine"}, {"click", "button", ""}, {"text", "output", "saved"},
		{"reload", "", ""}, {"value", "input", "pine"},
	})
	if err != nil || !report.OK || report.Assertions != 3 || report.Interactions != 3 {
		t.Fatalf("preview %+v err %v", report, err)
	}
	second, err := engine.checkProject(t.Context(), doc, 1280, []PreviewStep{{"value", "input", ""}})
	if err != nil || !second.OK {
		t.Fatalf("preview data crossed contexts %+v %v", second, err)
	}
	failed, err := engine.checkProject(t.Context(), doc, 390, []PreviewStep{{"text", "button", "wrong"}})
	if err != nil || failed.OK || failed.Problem == "" {
		t.Fatal("bad assertion passed", failed, err)
	}
	if engine.URL() != "about:blank" {
		t.Fatal("changed original page")
	}
	t.Run("authenticated gateway", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "index.html"), entry, 0600); err != nil {
			t.Fatal(err)
		}
		checkGatewayPreview(t, engine, root)
	})
}

// Exercise the owner-facing HTTP path separately. A gateway may return a
// login error with HTTP 200 for an opaque frame's unauthenticated resources.
func checkGatewayPreview(t *testing.T, engine *PlaywrightEngine, root *os.Root) {
	httpx.SetUIBase("/app/roundpen")
	defer httpx.SetUIBase("")
	sites := new(preview.Sites)
	mux := http.NewServeMux()
	sites.Mount(mux)
	ticket, err := sites.Issue(root, "fixture", "demo", false)
	if err != nil {
		t.Fatal(err)
	}
	defer sites.RevokeProject("fixture", "demo")
	var denied, reads, writes, errors atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "yes", Path: "/", HttpOnly: true})
			http.Redirect(w, r, "/app/roundpen/p/site/"+ticket+"/", 302)
			return
		case "/favicon.ico":
			w.WriteHeader(204)
			return
		}
		if _, err := r.Cookie("fixture"); err != nil {
			denied.Add(1)
			w.Write([]byte("invalid token"))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/_data/acceptance") {
			switch r.Method {
			case "PUT":
				writes.Add(1)
			case "GET":
				reads.Add(1)
			}
		}
		http.StripPrefix("/app/roundpen", mux).ServeHTTP(w, r)
	}))
	defer gateway.Close()
	page, err := engine.bctx.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	defer page.Close()
	page.SetDefaultTimeout(4000)
	page.OnPageError(func(error) { errors.Add(1) })
	page.OnConsole(func(msg pw.ConsoleMessage) {
		if msg.Type() == "error" {
			errors.Add(1)
		}
	})
	if _, err := page.Goto(gateway.URL); err != nil {
		t.Fatal(err)
	}
	frame := page.FrameLocator("iframe")
	if err := frame.Locator("input").Fill("pine"); err != nil {
		t.Fatal(err)
	}
	if err := frame.Locator("button").Click(); err != nil {
		t.Fatal(err)
	}
	if err := frame.Locator("output").WaitForFunction("el => el.innerText === 'saved'", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := frame.Locator("input").WaitForFunction("el => el.value === 'pine'", nil); err != nil {
		t.Fatal(err)
	}
	if denied.Load() != 0 || errors.Load() != 0 || reads.Load() != 2 || writes.Load() != 1 {
		t.Fatalf("denied=%d errors=%d reads=%d writes=%d", denied.Load(), errors.Load(), reads.Load(), writes.Load())
	}
}
