package browser

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Exploration is intentionally read-only. There is no click budget or
// page-script hook an untrusted call can use to enable interaction.
type ExploreOpts struct{ StartURL string }

// ExploreReport is what browser_explore returns.
type ExploreReport struct {
	StartURL string     `json:"startUrl"`
	Pages    []PageSeen `json:"pages"`
	Findings []Finding  `json:"findings"`
	Coverage Coverage   `json:"coverage"`
}

// PageSeen is one URL visited during the walk.
type PageSeen struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Nodes int    `json:"nodes"`
}

// Finding is one surprise: dead click, hover-revealed control, page error.
type Finding struct {
	Kind   string `json:"kind"` // dead_click | hover_reveal | page_error | skipped
	URL    string `json:"url"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail"`
}

// Coverage counts what the walker touched.
type Coverage struct {
	InteractiveSeen int `json:"interactiveSeen"`
	Hovered         int `json:"hovered"`
	Revealed        int `json:"revealed"`
	Clicked         int `json:"clicked"`
	Pages           int `json:"pages"`
}

// Explore navigates once and reads the resulting page without interacting.
func Explore(ctx context.Context, eng Engine, opts ExploreOpts) (*ExploreReport, error) {
	if eng == nil {
		return nil, fmt.Errorf("browser engine is required")
	}
	start := strings.TrimSpace(opts.StartURL)
	if err := ValidateStartURL(start); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := eng.Navigate(ctx, start); err != nil {
		return nil, err
	}
	snap, err := eng.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &ExploreReport{
		StartURL: PublicURL(start),
		Pages:    []PageSeen{{URL: PublicURL(snap.URL), Title: snap.Title, Nodes: len(snap.Nodes)}},
		Coverage: Coverage{Pages: 1, InteractiveSeen: len(snap.Nodes)},
		Findings: []Finding{},
	}, nil
}

func ValidateStartURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("url must be http(s) with a host")
	}
	return nil
}
