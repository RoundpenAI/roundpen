package preview

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/evanw/esbuild/pkg/api"
	xhtml "golang.org/x/net/html"
)

// A sandboxed document has an opaque origin. It cannot send fnOS's login
// cookie with module loads. Package assets from the pinned build only. Never
// execute build commands, load project configuration, read the host or use HTTP.
type assetReader struct {
	root      *os.Root
	mu        sync.Mutex
	remaining int64
	count     int
}

func (a *assetReader) read(name string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.count >= 128 || !allowedAsset(name) {
		return nil, errors.New("unsupported asset or too many assets")
	}
	a.count++
	st, err := a.root.Stat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > a.remaining {
		return nil, errors.New("missing or oversized asset")
	}
	f, err := a.root.Open(name)
	if err != nil {
		return nil, errors.New("unreadable asset")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, a.remaining+1))
	if err != nil || int64(len(b)) > a.remaining {
		return nil, errors.New("asset size limit")
	}
	a.remaining -= int64(len(b))
	return b, nil
}

func resolveAsset(dir, ref string) string {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || u.IsAbs() || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") {
		return ""
	}
	name := path.Join(dir, u.Path)
	if !allowedAsset(name) {
		return ""
	}
	return name
}

func (a *assetReader) bundle(name string, css bool, input []byte) ([]byte, error) {
	loader := api.LoaderJS
	if css {
		loader = api.LoaderCSS
	}
	if input == nil {
		var err error
		input, err = a.read(name)
		if err != nil {
			return nil, err
		}
	} else if a.count >= 128 {
		return nil, errors.New("too many scripts")
	} else {
		a.count++
	}
	plugin := api.Plugin{Name: "preview", Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
			if strings.HasPrefix(args.Path, "data:") || strings.HasPrefix(args.Path, "#") && args.Kind == api.ResolveCSSURLToken {
				return api.OnResolveResult{Path: args.Path, External: true}, nil
			}
			target := resolveAsset(path.Dir(args.Importer), args.Path)
			if target == "" {
				return api.OnResolveResult{}, errors.New("only relative build assets are supported")
			}
			return api.OnResolveResult{Namespace: "preview", Path: target}, nil
		})
		b.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: "preview"}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
			data, err := a.read(args.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			text := string(data)
			kind := api.LoaderDataURL
			switch strings.ToLower(path.Ext(args.Path)) {
			case ".js", ".mjs":
				kind = api.LoaderJS
			case ".css":
				kind = api.LoaderCSS
			case ".json":
				kind = api.LoaderJSON
			}
			return api.OnLoadResult{Contents: &text, Loader: kind}, nil
		})
	}}
	result := api.Build(api.BuildOptions{
		Stdin:  &api.StdinOptions{Contents: string(input), Sourcefile: name, Loader: loader},
		Bundle: true, Write: false, Format: api.FormatESModule, Platform: api.PlatformBrowser,
		TsconfigRaw: "{}", LogLevel: api.LogLevelSilent, Plugins: []api.Plugin{plugin},
	})
	if len(result.Errors) > 0 || len(result.OutputFiles) != 1 {
		return nil, errors.New("could not bundle relative imports")
	}
	return result.OutputFiles[0].Contents, nil
}

func (a *assetReader) inline(n *xhtml.Node) error {
	attr := func(key string) string {
		for _, v := range n.Attr {
			if v.Key == key {
				return strings.ToLower(strings.TrimSpace(v.Val))
			}
		}
		return ""
	}
	if n.Data == "script" && attr("type") == "module" && attr("src") == "" && n.FirstChild != nil {
		data, err := a.bundle("index.js", false, []byte(n.FirstChild.Data))
		if err != nil {
			return err
		}
		n.RemoveChild(n.FirstChild)
		n.Attr = append(n.Attr, xhtml.Attribute{Key: "src", Val: "data:text/javascript;base64," + base64.StdEncoding.EncodeToString(data)})
		return nil
	}
	for i, v := range n.Attr {
		if v.Val == "" || strings.HasPrefix(v.Val, "data:") {
			continue
		}
		switch n.Data {
		case "script", "img", "source", "video", "audio":
			if v.Key != "src" && !(n.Data == "video" && v.Key == "poster") {
				continue
			}
		case "link":
			if v.Key != "href" {
				continue
			}
			switch attr("rel") {
			case "modulepreload", "preload", "prefetch":
				n.Attr[i].Val = ""
				continue
			case "stylesheet", "icon":
			default:
				continue
			}
		default:
			continue
		}
		name := resolveAsset(".", v.Val)
		if name == "" {
			continue
		}
		var data []byte
		var err error
		typ := strings.Split(mime.TypeByExtension(path.Ext(name)), ";")[0]
		switch {
		case n.Data == "script" && attr("type") == "module":
			data, err = a.bundle(name, false, nil)
			typ = "text/javascript"
		case n.Data == "link" && attr("rel") == "stylesheet":
			data, err = a.bundle(name, true, nil)
			typ = "text/css"
		default:
			data, err = a.read(name)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		n.Attr[i].Val = "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	return nil
}

//go:embed frame-parent.js
var frameParent string

//go:embed frame-data.js
var frameData string

// Limit simultaneous in-memory builds on small NAS devices.
var packaging = make(chan struct{}, 2)

const FramePolicy = "default-src 'none'; frame-src 'self'; script-src 'unsafe-inline' data: blob: 'wasm-unsafe-eval'; style-src 'unsafe-inline' data:; img-src data: blob:; font-src data:; media-src data: blob:; worker-src blob:; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"

// FrameHTML is shared by gateway previews and isolated browser tests. No
// project markup or JS ever runs in the outer, authenticated document.
func FrameHTML(root *os.Root, body []byte, test bool) (string, error) {
	select {
	case packaging <- struct{}{}:
		defer func() { <-packaging }()
	default:
		return "", errors.New("preview busy, retry shortly")
	}
	if len(body) > MaxHTMLBytes {
		return "", errors.New("oversized entry point")
	}
	doc, err := xhtml.Parse(bytes.NewReader(relativeAssets(body)))
	if err != nil {
		return "", err
	}
	a := &assetReader{root: root, remaining: 16 << 20}
	var head *xhtml.Node
	title := "Roundpen"
	for n := range doc.Descendants() {
		if n.Type != xhtml.ElementNode {
			continue
		}
		if n.Data == "head" {
			head = n
		}
		if n.Data == "title" && n.FirstChild != nil {
			title = n.FirstChild.Data
		}
		if err := a.inline(n); err != nil {
			return "", err
		}
	}
	if head == nil {
		return "", errors.New("missing HTML head")
	}
	bridge := &xhtml.Node{Type: xhtml.ElementNode, Data: "script"}
	bridge.AppendChild(&xhtml.Node{Type: xhtml.TextNode, Data: frameData})
	head.InsertBefore(bridge, head.FirstChild)
	head.InsertBefore(&xhtml.Node{Type: xhtml.ElementNode, Data: "meta", Attr: []xhtml.Attribute{{Key: "http-equiv", Val: "Content-Security-Policy"}, {Key: "content", Val: "connect-src 'none'; frame-src 'none'"}}}, bridge)
	var child strings.Builder
	if err := xhtml.Render(&child, doc); err != nil {
		return "", err
	}
	if child.Len() > 32<<20 {
		return "", errors.New("packaged preview exceeds 32 MiB")
	}
	return fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title><link rel="icon" href="data:,"><style>body{margin:0}iframe{display:block;width:100%%;height:100dvh;border:0}</style></head><body><script>const testing=%t;%s</script><iframe title="%s" sandbox="allow-scripts allow-forms" referrerpolicy="no-referrer" srcdoc="%s"></iframe></body></html>`, html.EscapeString(title), test, frameParent, html.EscapeString(title), html.EscapeString(child.String())), nil
}
