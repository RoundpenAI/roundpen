package browser

import (
	_ "embed"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Shared page-side scripts and UA used by every engine implementation.

//go:embed snapshot.js
var snapshotJS string

// desktopChromeUA looks like a normal desktop Chrome (no HeadlessChrome token).
const desktopChromeUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// stealthInitJS strips the most common automation globals before page scripts run.
const stealthInitJS = `(() => {
  try {
    Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
  } catch (e) {}
  try {
    // Chrome automation often leaves an empty chrome.runtime; keep a stub.
    window.chrome = window.chrome || { runtime: {} };
  } catch (e) {}
  try {
    const orig = navigator.permissions && navigator.permissions.query;
    if (orig) {
      navigator.permissions.query = (params) =>
        params && params.name === 'notifications'
          ? Promise.resolve({ state: Notification.permission })
          : orig(params);
    }
  } catch (e) {}
})()`

// snapshotText keeps page prose separate from the actionable refs.
func snapshotText(s Snapshot, visibleText string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Page: %s\n- URL: %s\n", s.Title, s.URL)
	for _, n := range s.Nodes {
		name := n.Name
		if name == "" {
			name = n.Tag
		}
		fmt.Fprintf(&b, "- %s %q [ref=%s]", n.Role, name, n.Ref)
		if n.Value != "" && n.Role == "textbox" {
			fmt.Fprintf(&b, " value=%q", n.Value)
		}
		if n.Disabled {
			b.WriteString(" [disabled]")
		}
		if n.Checked != nil {
			fmt.Fprintf(&b, " [checked=%t]", *n.Checked)
		}
		b.WriteByte('\n')
	}
	if visibleText != "" {
		fmt.Fprintf(&b, "- Visible text: %q\n", visibleText)
	}
	return b.String()
}

// PublicURL strips credentials, query strings, fragments and opaque payloads
// before browser information reaches a transcript or a status response.
func PublicURL(raw string) string {
	if raw == "about:blank" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

var renderedLink = regexp.MustCompile(`https?://[^\s<>"']+`)

func safeText(s string) string { return renderedLink.ReplaceAllStringFunc(s, PublicURL) }
