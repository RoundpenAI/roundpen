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
	"sync/atomic"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/RoundpenAI/roundpen/internal/secretbox"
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
			'<input><input><input type="text" value="secret-text"><div contenteditable="true" aria-label="Post">draft</div>'}, 60)</script>`)
		raw, _ := json.Marshal(s.Nodes)
		if len(s.Nodes) != 4 || strings.Contains(string(raw), "secret-text") || s.Nodes[3].Role != "textbox" {
			t.Fatalf("unexpected form snapshot: %s", raw)
		}
		if err := eng.Type(ctx, s.Nodes[3].Ref, "你好", false); err != nil || eval(t, "document.querySelector('div').innerText") != `"你好"` {
			t.Fatalf("edit: %v", err)
		}
	})
	t.Run("private pages", func(t *testing.T) {
		for reason, html := range map[string]string{"login": `<input type=password value="secret">`, "otp": `<input autocomplete="one-time-code" value="123456">`, "challenge": `<iframe title="hCaptcha"></iframe>`, "device": "扫码登录"} {
			s := open(t, html+"<p>private</p>")
			if s.NeedsUser != reason || s.Text != "" || len(s.Nodes) > 0 {
				t.Fatalf("%s: %+v", reason, s)
			}
		}
	})
	t.Run("user upload binds an HTTPS file input", func(t *testing.T) {
		const target = "https://upload.test/form"
		if err := eng.active().Route(target, func(route playwright.Route) {
			_ = route.Fulfill(playwright.RouteFulfillOptions{Body: `<input type="file">`, ContentType: playwright.String("text/html")})
		}); err != nil {
			t.Fatal(err)
		}
		if err := eng.Navigate(ctx, target); err != nil {
			t.Fatal(err)
		}
		upload := func(s string) error { return eng.SetUpload(ctx, s, "bill.csv", "text/csv", []byte("ok")) }
		if upload(target) == nil {
			t.Fatal("upload accepted without takeover")
		}
		eng.private.Store(true)
		defer eng.private.Store(false)
		if upload("https://other.test/form") == nil {
			t.Fatal("upload accepted for wrong origin")
		}
		if err := upload(target); err != nil {
			t.Fatal(err)
		}
		if got := eval(t, `document.querySelector("input").files[0].name`); got != `"bill.csv"` {
			t.Fatal("missing file")
		}
	})
	t.Run("rendered code and link", func(t *testing.T) {
		if s := open(t, `<p>您的验证码是 849276</p>`); s.NeedsUser != "otp" || s.Text != "" {
			t.Fatal("rendered code exposed")
		}
		s := open(t, `<a href="https://example.test/?token=hidden">https://example.test/?token=hidden</a>`)
		raw, _ := json.Marshal(s)
		if strings.Contains(string(raw), "hidden") {
			t.Fatal("link text exposed query")
		}
	})
	t.Run("private iframe", func(t *testing.T) {
		snap := open(t, `<button>pay</button><iframe srcdoc="<input type=password>"></iframe>`)
		if snap.NeedsUser != "login" || len(snap.Nodes) > 0 {
			t.Fatalf("unsafe embedded login %+v", snap)
		}
	})
	t.Run("receipt after takeover", func(t *testing.T) {
		s := open(t, `<h1>提交成功</h1><p>测试名称　NAS</p><div>回执 <span>AB1234</span></div>
			<p hidden>private</p><input value="private"><a href="#retry">再试一次</a>`)
		// Exclude the data: URL, which contains the entire source of the fixture.
		text := strings.Replace(s.Text, s.URL, "", 1)
		if !strings.Contains(text, "测试名称 NAS") || !strings.Contains(text, "回执 AB1234") ||
			strings.Contains(text, "private") || strings.Count(text, "提交成功") != 1 ||
			len(s.Nodes) != 3 || s.Nodes[2].Role != "link" {
			t.Fatalf("unexpected receipt snapshot: %s", text)
		}
		eval(t, `document.body.innerHTML = '<p>结果 ' + '字'.repeat(10000) + ' 完成</p>'`)
		after, err := eng.Snapshot(ctx)
		if err != nil || len(after.Nodes) != 0 || !strings.Contains(after.Text, "结果") ||
			!strings.Contains(after.Text, "完成") || len([]rune(after.Text)) > 5000 {
			t.Fatalf("expected bounded text on a page without controls: %d bytes, %v", len(after.Text), err)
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
	box, _ := secretbox.New(make([]byte, 32))
	attached := func() *PlaywrightEngine {
		e, err := newPlaywrightEngine(t.Context(), d, pwAttach{LaunchPath: chrome, StorageStatePath: state, box: box, scope: "test"})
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
			t.Fatal("plaintext storage")
		}
		if secretbox.IsSealed(string(data)) {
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
	if _, err := connectCandidate(ctx, pw, srv.URL, "", false); err == nil || time.Since(start) > 2*time.Second {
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

func TestChromeTakeoverKeepsAgentPage(t *testing.T) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("set CHROME_PATH to run with a local Chrome")
	}
	var visits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/form?q=test", http.StatusFound)
			return
		}
		if r.URL.Path == "/form" {
			visits.Add(1)
		}
		_, _ = w.Write([]byte("<title>test</title><input>"))
	}))
	defer srv.Close()
	ctx := t.Context()
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	const key, chat = "browser-a", "chat-a"
	src := Source{Provider: "host"}
	// The HTTP fixture is on loopback, so only use a local test endpoint.
	if endpoint := os.Getenv("ROUNDPEN_TEST_BROWSER_WS"); strings.HasPrefix(endpoint, "ws://127.0.0.1:") {
		src = Source{Provider: "remote", Endpoint: endpoint}
	}
	h.SetSource(key, src)
	s, err := h.EnsureAgent(ctx, key, chat, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Engine.Navigate(ctx, srv.URL+"/start"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Engine.Evaluate(ctx, "document.querySelector('input').value='unsaved'"); err != nil {
		t.Fatal(err)
	}
	st := h.AgentStatus(key, chat)
	if st.URL != srv.URL+"/form" {
		t.Fatalf("status did not follow redirect: %+v", st)
	}
	if _, err := h.SetAgentTakeover(ctx, key, chat, st.PageID, true, false); err != nil {
		t.Fatal(err)
	}
	e, err := h.AgentEngine(key, chat, st.PageID, true)
	if err != nil || e != s.Engine {
		t.Fatalf("takeover changed engine: %v", err)
	}
	if got, err := e.Evaluate(ctx, "document.querySelector('input').value"); err != nil || string(got) != `"unsaved"` || visits.Load() != 1 {
		t.Fatalf("form lost during handoff: %s, %v, visits=%d", got, err, visits.Load())
	}
	if err := e.(*PlaywrightEngine).browser.Close(); err != nil {
		t.Fatal(err)
	}
	if lost := h.AgentStatus(key, chat); lost.ReopenURL != st.URL || lost.Attached {
		t.Fatalf("lost last page: %+v", lost)
	}
	next, err := h.SetAgentTakeover(ctx, key, chat, st.PageID, true, true)
	if err != nil || next.URL != st.URL || visits.Load() != 2 || !next.Takeover {
		t.Fatalf("explicit reopen: %+v, %v, visits=%d", next, err, visits.Load())
	}
}

func TestBrowserlessRejectedTimeoutFallsBack(t *testing.T) {
	if os.Getenv("PLAYWRIGHT_DRIVER_PATH") == "" && os.Getenv("PLAYWRIGHT_CLI_PATH") == "" {
		t.Skip("requires a local Playwright driver")
	}
	queries := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.Query().Get("timeout")
		http.Error(w, "Bad Request", http.StatusBadRequest)
	}))
	defer srv.Close()
	d := &pwDriver{}
	defer d.stop()
	pw, err := d.get()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = connectCandidate(t.Context(), pw, srv.URL+"/chrome", "", true); err == nil {
		t.Fatal("server rejected both handshakes")
	}
	if len(queries) != 2 || <-queries != "600000" || <-queries != "" {
		t.Fatalf("expected one retry without the session timeout: %v", err)
	}
}

func TestChromeBoundActionAndPopup(t *testing.T) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("requires local Chrome")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/login" {
			_, _ = w.Write([]byte(`<input type="password">`))
			return
		}
		_, _ = w.Write([]byte(`<p>金额 10</p><button onclick="window.open('/login')">确认</button>`))
	}))
	defer srv.Close()
	ctx := t.Context()
	h := NewHub(t.TempDir(), nil)
	defer h.Close()
	src := Source{Provider: "host"}
	profile := Profile{ID: "ephemeral"}
	s, err := h.Claim(ctx, "key", "chat", src, profile)
	if err != nil {
		t.Fatal(err)
	}
	e := s.Engine.(*PlaywrightEngine)
	if err = e.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	snap, err := e.Snapshot(ctx)
	if err != nil || len(snap.Nodes) == 0 {
		t.Fatal("missing button")
	}
	ref := snap.Nodes[0].Ref
	_, bind, err := h.PrepareAction(ctx, "key", "chat", ref)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.Evaluate(ctx, `document.querySelector("p").textContent="金额 100"`)
	called := false
	_, err = h.WithAgent(bind(ctx), "key", "chat", "user", "assistant", src, profile, func(*Session) (string, error) { called = true; return "", nil })
	if err != ErrPageChanged || called {
		t.Fatal("approval survived amount change")
	}
	before := h.AgentStatus("key", "chat")
	if err = e.Click(ctx, ref); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(4 * time.Second); !strings.HasSuffix(e.URL(), "/login"); {
		if time.Now().After(until) {
			t.Fatal("missing login popup")
		}
		time.Sleep(50 * time.Millisecond)
	}
	st := h.AgentStatus("key", "chat")
	if st.TabCount != 2 || st.PageID == before.PageID {
		t.Fatalf("popup status %+v", st)
	}
	if snap, err = e.Snapshot(ctx); err != nil || snap.NeedsUser != "login" {
		t.Fatalf("popup %+v %v", snap, err)
	}
	if err := e.active().Close(); err != nil {
		t.Fatal(err)
	}
	if st := h.AgentStatus("key", "chat"); st.TabCount != 1 || !st.Attached || st.URL != srv.URL+"/" {
		t.Fatalf("opener %+v", st)
	}
}

func TestChromeDownloadReceipt(t *testing.T) {
	if os.Getenv("CHROME_PATH") == "" {
		t.Skip("requires local Chrome")
	}
	const invoice = "month,total\n2026-12,10\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bill":
			w.Header().Set("Content-Type", "text/csv")
			w.Header().Set("Content-Disposition", "attachment; filename=secret-user.csv")
			_, _ = w.Write([]byte(invoice))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<a download href="/bill?token=sensitive">Download</a>`))
		}
	}))
	defer srv.Close()
	d := &pwDriver{}
	defer d.stop()
	e, err := newPlaywrightEngine(t.Context(), d, pwAttach{LaunchPath: os.Getenv("CHROME_PATH")})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	if err = e.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	snap, err := e.Snapshot(ctx)
	if err != nil || len(snap.Nodes) == 0 {
		t.Fatal("link unavailable")
	}
	if err = e.Click(ctx, snap.Nodes[0].Ref); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); snap.Download == nil; {
		if time.Now().After(until) {
			t.Fatal("no download event")
		}
		snap, err = e.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "secret-user") || strings.Contains(string(raw), "sensitive") {
		t.Fatal("private file metadata in snapshot")
	}
	info, body, err := e.TakeDownload(ctx, snap.Download.ID)
	if err != nil || string(body) != invoice || info.Extension != ".csv" {
		t.Fatalf("download %v %v", info, err)
	}
	if _, _, err = e.TakeDownload(ctx, snap.Download.ID); err == nil {
		t.Fatal("download replayed")
	}
	if validateDownload(".pdf", []byte("<html>login</html>")) || validateDownload(".csv", nil) {
		t.Fatal("invalid receipt accepted")
	}
}
