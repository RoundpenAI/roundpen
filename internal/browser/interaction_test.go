package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// CHROME_PATH lets these fixtures run locally without a CDP service, internet
// access from the browser, or a real user's browser profile.
func TestChromeInteractions(t *testing.T) {
	chrome := os.Getenv("CHROME_PATH")
	if chrome == "" {
		t.Skip("set CHROME_PATH to run with a local Chrome")
	}
	d := &pwDriver{}
	t.Cleanup(d.stop)
	eng, err := newPlaywrightEngine(t.Context(), d, pwAttach{LaunchPath: chrome})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	ctx := t.Context()
	open := func(t *testing.T, html string) Snapshot {
		t.Helper()
		if err := eng.Navigate(ctx, "data:text/html;charset=utf-8,"+url.PathEscape(html)); err != nil {
			t.Fatal(err)
		}
		snap, err := eng.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	eval := func(t *testing.T, js string) string {
		t.Helper()
		raw, err := eng.Evaluate(ctx, js)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	t.Run("reorder and hidden elements", func(t *testing.T) {
		s := open(t, `<button>Hide</button><button onclick="document.title='right'">Save</button>`)
		ref := s.Nodes[1].Ref
		eval(t, `document.querySelector('button').hidden = true; document.body.insertAdjacentHTML('beforeend','<button>Wrong</button>')`)
		after, err := eng.Snapshot(ctx)
		if err != nil || after.Nodes[0].Ref != ref {
			t.Fatalf("Save ref %s changed: %+v %v", ref, after.Nodes, err)
		}
		if err := eng.Click(ctx, ref); err != nil || eval(t, "document.title") != `"right"` {
			t.Fatalf("wrong click: %v", err)
		}
	})
	t.Run("unique rerender and submit", func(t *testing.T) {
		s := open(t, `<form onsubmit="event.preventDefault();document.title=document.querySelector('input').value">
			<input id="search" placeholder="Query"></form>`)
		eval(t, `document.querySelector('form').innerHTML = '<input id="search" placeholder="Query">' `)
		if err := eng.Type(ctx, s.Nodes[0].Ref, "测试", true); err != nil || eval(t, "document.title") != `"测试"` {
			t.Fatalf("replacement input: %v", err)
		}
	})
	t.Run("ambiguous and changed targets", func(t *testing.T) {
		s := open(t, `<button name="action" onclick="document.title='bad'">Save</button>`)
		ref := s.Nodes[0].Ref
		eval(t, `document.body.innerHTML = '<button name="action">Save</button>'.repeat(2)`)
		if err := eng.Click(ctx, ref); err == nil || !strings.Contains(err.Error(), "snapshot") {
			t.Fatalf("ambiguous ref: %v", err)
		}
		s = open(t, `<button onclick="document.title='bad'">Save</button>`)
		if err := eng.Click(ctx, ref); err == nil {
			t.Fatal("reused previous document's ref")
		}
		eval(t, `document.querySelector('button').textContent='Delete'`)
		if err := eng.Click(ctx, s.Nodes[0].Ref); err == nil {
			t.Fatal("clicked a repurposed node")
		}
	})
	t.Run("rendered controls and sensitive input", func(t *testing.T) {
		s := open(t, `<body><script>setTimeout(()=>{document.body.innerHTML =
			'<input><input><input type="password" value="secret-text"><div contenteditable="true" aria-label="Post">draft</div>'}, 60)</script>`)
		raw, _ := json.Marshal(s.Nodes)
		if len(s.Nodes) != 4 || strings.Contains(string(raw), "secret-text") || s.Nodes[3].Role != "textbox" {
			t.Fatalf("unexpected form snapshot: %s", raw)
		}
		if err := eng.Type(ctx, s.Nodes[3].Ref, "你好", false); err != nil || eval(t, "document.querySelector('div').innerText") != `"你好"` {
			t.Fatalf("edit: %v", err)
		}
	})
	t.Run("cancelled operation", func(t *testing.T) {
		s := open(t, `<button onclick="document.title='bad'">Go</button>`)
		aborted, cancel := context.WithCancel(ctx)
		cancel()
		if err := eng.Click(aborted, s.Nodes[0].Ref); err != context.Canceled || eval(t, "document.title") == `"bad"` {
			t.Fatalf("cancelled click: %v", err)
		}
	})
}

func TestChromeProfileAfterDisconnect(t *testing.T) {
	chrome := os.Getenv("CHROME_PATH")
	if chrome == "" {
		t.Skip("set CHROME_PATH to run with a local Chrome")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>test</title>"))
	}))
	defer srv.Close()
	d := &pwDriver{}
	defer d.stop()
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "storage.json")
	attached := func() *PlaywrightEngine {
		e, err := newPlaywrightEngine(t.Context(), d, pwAttach{LaunchPath: chrome, StorageStatePath: state})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Navigate(ctx, srv.URL); err != nil {
			_ = e.Close()
			t.Fatal(err)
		}
		return e
	}
	e := attached()
	defer e.Close()
	if _, err := e.Evaluate(ctx, `document.cookie="session=live"; localStorage.setItem("test","kept")`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); ; {
		data, _ := os.ReadFile(state)
		if strings.Contains(string(data), "kept") {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no live profile checkpoint")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := e.browser.Close(); err != nil {
		t.Fatal(err)
	}
	next := attached()
	defer next.Close()
	if got, err := next.Evaluate(ctx, `[document.cookie, localStorage.getItem("test")]`); err != nil || string(got) != `["session=live","kept"]` {
		t.Fatalf("profile not restored: %s %v", got, err)
	}
}

func TestCDPConnectRespectsCallerDeadline(t *testing.T) {
	if os.Getenv("PLAYWRIGHT_DRIVER_PATH") == "" && os.Getenv("PLAYWRIGHT_CLI_PATH") == "" {
		t.Skip("requires a local Playwright driver")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	d := &pwDriver{}
	defer d.stop()
	pw, err := d.get()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := connectCandidate(ctx, pw, srv.URL, ""); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("deadline exceeded across CDP paths: %s, %v", time.Since(start), err)
	}
}

func TestDriverRetryAfterInstallFailure(t *testing.T) {
	cli := os.Getenv("PLAYWRIGHT_CLI_PATH")
	if os.Getenv("PLAYWRIGHT_DRIVER_PATH") == "" && cli == "" {
		t.Skip("requires a local Playwright driver")
	}
	d := &pwDriver{}
	defer d.stop()
	t.Setenv("PLAYWRIGHT_CLI_PATH", filepath.Join(t.TempDir(), "missing-cli.js"))
	if _, err := d.get(); err == nil {
		t.Fatal("missing driver was accepted")
	}
	t.Setenv("PLAYWRIGHT_CLI_PATH", cli)
	if _, err := d.get(); err != nil {
		t.Fatalf("failed to recover after the driver became available: %v", err)
	}
}
