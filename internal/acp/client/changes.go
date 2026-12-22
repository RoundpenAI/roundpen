package client

import (
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// UI-only metadata. A location alone is not proof that a file was changed.
type FileChange struct {
	Path   string  `json:"path"`
	Line   *int    `json:"line,omitempty"`
	Before *string `json:"before,omitempty"`
	After  *string `json:"after,omitempty"`
}

func previewText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func changePreview(content []acp.ToolCallContent, locations []acp.ToolCallLocation) []FileChange {
	var out []FileChange
	seen := map[string]bool{}
	for _, c := range content {
		if c.Diff == nil || c.Diff.Path == "" {
			continue
		}
		d := c.Diff
		next := previewText(d.NewText, 2048)
		f := FileChange{Path: previewText(d.Path, 1024), After: &next}
		if d.OldText != nil {
			prev := previewText(*d.OldText, 2048)
			f.Before = &prev
		}
		out = append(out, f)
		seen[d.Path] = true
		if len(out) == 16 {
			return out
		}
	}
	for _, l := range locations {
		if l.Path == "" || seen[l.Path] {
			continue
		}
		out = append(out, FileChange{Path: previewText(l.Path, 1024), Line: l.Line})
		if len(out) == 16 {
			break
		}
	}
	return out
}
