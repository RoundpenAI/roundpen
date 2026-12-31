package preview

import (
	"bytes"
	"io"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// AssetCheck covers the entry point and direct script/stylesheet references.
// It never executes project code, starts a server or creates a preview ticket.
type AssetCheck struct {
	OK       bool     `json:"ok"`
	Checked  int      `json:"checked"`
	Problems []string `json:"problems,omitempty"`
}

func CheckAssets(root *os.Root) *AssetCheck {
	check := &AssetCheck{}
	problem := func(msg string) *AssetCheck {
		if len(check.Problems) < 6 {
			check.Problems = append(check.Problems, msg)
		}
		return check
	}
	f, err := root.Open("index.html")
	if err != nil {
		return problem("unreadable index.html")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, MaxHTMLBytes+1))
	if err != nil || len(body) > MaxHTMLBytes || len(bytes.TrimSpace(body)) == 0 {
		return problem("empty, unreadable or oversized index.html")
	}
	z := html.NewTokenizer(bytes.NewReader(relativeAssets(body)))
	for {
		switch z.Next() {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return problem("could not parse index.html")
			}
			check.OK = len(check.Problems) == 0
			return check
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := z.TagName()
			script := string(tag) == "script"
			if !script && string(tag) != "link" {
				continue
			}
			var ref, rel string
			var found bool
			for more {
				k, v, next := z.TagAttr()
				more = next
				if script && string(k) == "src" || !script && string(k) == "href" {
					ref, found = strings.TrimSpace(string(v)), true
				}
				if string(k) == "rel" {
					rel = strings.ToLower(string(v))
				}
			}
			if !found || !script && !slices.Contains(strings.Fields(rel), "stylesheet") {
				continue
			}
			if check.Checked >= 128 {
				return problem("asset check limit reached")
			}
			check.Checked++
			// Only look inside this build. Never request URLs or echo query
			// parameters, signed external URLs or arbitrary file contents.
			u, err := url.Parse(ref)
			if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(u.Path, "/") {
				problem("script or stylesheet must use a relative asset path")
				continue
			}
			name := path.Clean(u.Path)
			if len(name) > 160 || !allowedAsset(name) {
				problem("unsupported script or stylesheet path")
				continue
			}
			st, err := root.Stat(name)
			if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				problem("missing or empty: " + name)
			}
		}
	}
}
