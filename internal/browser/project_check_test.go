package browser

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/preview"
)

func TestLocalProjectCheck(t *testing.T) {
	bin := os.Getenv("ROUNDPEN_TEST_CHROME")
	if bin == "" {
		t.Skip("set ROUNDPEN_TEST_CHROME to run a local isolated browser")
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
}
