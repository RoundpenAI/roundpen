package preview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrameAssets(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for file, data := range map[string]string{
		"assets/main.js":   "import {value} from './value.js'; console.log(value)",
		"assets/value.js":  "export const value = 'pine'",
		"assets/style.css": "body{background-image:url(./image.svg)}",
		"assets/image.svg": "<svg/>",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	html := `<title>&lt;/title&gt;&lt;script&gt;leak()&lt;/script&gt;</title>
	<link href="/assets/style.css" rel="stylesheet">
	<script type="module" src="./assets/main.js?v=1"></script>
	<script type="module">import './assets/main.js'</script><img src="./assets/image.svg"><script>console.log('child')</script>`
	doc, err := FrameHTML(root, []byte(html), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`sandbox="allow-scripts allow-forms"`, "const testing=false", "data:text/javascript;base64,", "data:text/css;base64,", "data:image/svg+xml;base64,"} {
		if !strings.Contains(doc, want) {
			t.Fatal("missing", want)
		}
	}
	if strings.Count(doc, "<script>") != 1 || strings.Contains(doc, "allow-same-origin") || strings.Contains(doc, "<script>leak()") {
		t.Fatal("untrusted content in outer document")
	}
	for _, ref := range []string{"../outside.js", ".git/key.json", "https://other/file.js", "%2E%2E/x.js", "/secret.js", "missing.js"} {
		if err := os.WriteFile(filepath.Join(dir, "entry.js"), []byte("import '"+ref+"'"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := FrameHTML(root, []byte(`<script type="module" src="entry.js"></script>`), true); err == nil {
			t.Fatal("allowed", ref)
		}
	}
}
