package sysagent

import (
	"strings"
	"testing"
)

func TestAttachmentPaths(t *testing.T) {
	const path = "/workspace/attachments/rp-0123456789abcdef0123456789abcdef.png"
	const block = "\n\n[Image #1] " + path
	for _, invalid := range []string{
		path, block + " trailing", block + "\nmore", block + "\n[Image #1] " + path,
		strings.Replace(block, "attachments/", "attachments/../", 1),
		strings.Replace(block, ".png", ".svg", 1),
		strings.Replace(block, "/workspace", "https://example.com", 1),
	} {
		if len(promptImages(invalid)) != 0 {
			t.Errorf("accepted %q", invalid)
		}
	}
	if got := promptImages("描述" + block + "\n[Image #2] " + path); len(got) != 2 || got[1] != path {
		t.Fatal(got)
	}
}
