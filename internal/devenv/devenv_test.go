package devenv

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapIsExplicitAndOnlineOnly(t *testing.T) {
	req := Request{Repository: ".", Bootstrap: true}
	for _, tc := range []struct {
		prepare, offline bool
		mode             string
	}{
		{false, false, "check"}, {true, true, "check"}, {true, false, "bootstrap"},
	} {
		cmd := Command(req, tc.prepare, tc.offline, true, "cn")
		if cmd.Cmd[6] != tc.mode || !strings.Contains(cmd.Cmd[len(cmd.Cmd)-1], `"prepare":false`) {
			t.Fatalf("bootstrap must never also prepare tools: %s", tc.mode)
		}
	}
}

// Use the actual guest logic with a fake archive provider. No network, root
// privileges or installed Node.js version is needed on the build machine.
func TestToolchainCache(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python required for guest tests")
	}
	script, err := filepath.Abs("testdata/guest.py")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), python, "-I", "-B", "-S", script, "{}", root)
	cmd.Dir = t.TempDir()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("guest: %v\n%s", err, out)
	}
}

func TestShellUserBin(t *testing.T) {
	for _, home := range []string{"/home/roundpen", "/tmp", "/"} {
		cmd := exec.Command("sh", "-c", ShellPrefix+ShellPrefix+`printf '%s' "$PATH"`)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		want := "/usr/bin:/bin"
		if home == "/home/roundpen" {
			want += ":/home/roundpen/.local/bin"
		}
		if !strings.HasSuffix(string(out), want) {
			t.Fatalf("HOME=%s PATH=%s", home, out)
		}
	}
}
