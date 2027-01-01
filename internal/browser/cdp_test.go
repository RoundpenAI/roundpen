// internal/browser/cdp_test.go
package browser

import (
	"reflect"
	"testing"
)

func TestCandidatePaths(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{"/chrome", "/chromium", "/"}},
		{"/", []string{"/chrome", "/chromium", "/"}},
		{"/chrome", []string{"/chrome"}},
		{"/chromium", []string{"/chromium"}},
		{"/ws/v2", []string{"/ws/v2"}},
	}
	for _, c := range cases {
		got := candidatePaths(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("candidatePaths(%q) = %v, want %v", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("candidatePaths(%q) = %v, want %v", c.in, got, c.want)
			}
		}
	}
}

func TestCandidatePathsTrailingSlash(t *testing.T) {
	if got, want := candidatePaths("/chrome/"), []string{"/chrome"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("candidatePaths(%q) = %v, want %v", "/chrome/", got, want)
	}
	want := []string{"/chrome", "/chromium", "/"}
	if got := candidatePaths("/"); !reflect.DeepEqual(got, want) {
		t.Fatalf("candidatePaths(%q) = %v, want %v", "/", got, want)
	}
}

func TestBuildWSURLPathWithoutLeadingSlash(t *testing.T) {
	got, err := buildWSURL("http://h:3000", "chrome", "")
	if err != nil {
		t.Fatalf("buildWSURL: %v", err)
	}
	if want := "ws://h:3000/chrome"; got != want {
		t.Fatalf("buildWSURL = %q, want %q", got, want)
	}
}

func TestBuildWSURLErrors(t *testing.T) {
	cases := []struct {
		endpoint string
		path     string
		token    string
	}{
		{"ftp://h/x", "/chrome", ""},
		{"http://", "/chrome", ""},
		{"not a url", "/chrome", ""},
	}
	for _, c := range cases {
		if got, err := buildWSURL(c.endpoint, c.path, c.token); err == nil {
			t.Fatalf("buildWSURL(%q, %q, %q) = %q, want error", c.endpoint, c.path, c.token, got)
		}
	}
}

func TestBuildWSURL(t *testing.T) {
	cases := []struct {
		endpoint string
		path     string
		token    string
		want     string
	}{
		{"http://10.10.1.3:3000", "/chrome", "", "ws://10.10.1.3:3000/chrome"},
		{"https://cloud.example/", "/chrome", "a b&c", "wss://cloud.example/chrome?token=a+b%26c"},
		{"ws://127.0.0.1:1234/chrome", "/chrome", "tok", "ws://127.0.0.1:1234/chrome?token=tok"},
		{"wss://cloud.example/chrome?foo=1", "/chrome", "tok", "wss://cloud.example/chrome?foo=1&token=tok"},
	}
	for _, c := range cases {
		got, err := buildWSURL(c.endpoint, c.path, c.token)
		if err != nil {
			t.Fatalf("buildWSURL(%q, %q, %q): %v", c.endpoint, c.path, c.token, err)
		}
		if got != c.want {
			t.Fatalf("buildWSURL(%q, %q, %q) = %q, want %q", c.endpoint, c.path, c.token, got, c.want)
		}
	}
}

func TestBrowserlessSessionURL(t *testing.T) {
	for raw, want := range map[string]string{
		"ws://local/chrome":               "ws://local/chrome?timeout=600000",
		"wss://local/chromium?token=x":    "wss://local/chromium?token=x&timeout=600000",
		"ws://local/chrome?timeout=75000": "ws://local/chrome?timeout=75000",
		"ws://local/devtools/browser/abc": "ws://local/devtools/browser/abc",
		"ws://local/":                     "ws://local/",
	} {
		if got := browserlessSessionURL(raw); got != want {
			t.Errorf("browserlessSessionURL(%q)=%q, want %q", raw, got, want)
		}
	}
}
