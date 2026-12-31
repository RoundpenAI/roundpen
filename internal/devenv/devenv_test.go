package devenv

import (
	"os"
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

func TestManagedToolsWithoutScope(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".roundpen/dev/v1")
	arch, err := exec.Command("uname", "-m").Output()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "tools/linux-"+strings.TrimSpace(string(arch))+"-glibc")
	for _, bin := range []string{"runtime/bin/python3", "shims/node"} {
		file := filepath.Join(root, bin)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("#!/bin/sh\necho python\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	shim, err := os.ReadFile("shim.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shims/node"), shim, 0700); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"22", "24"} {
		dir := filepath.Join(cache, "node-"+v)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "node"), []byte("#!/bin/sh\necho "+v+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	sys := filepath.Join(home, "sys")
	if err := os.Mkdir(sys, 0700); err != nil {
		t.Fatal(err)
	}
	uname, err := exec.LookPath("uname")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(uname, filepath.Join(sys, "uname")); err != nil {
		t.Fatal(err)
	}
	prefix := strings.ReplaceAll(ShellPrefix, "/home/roundpen", home)
	for _, want := range []string{"22", "system"} {
		cmd := exec.Command("sh", "-c", prefix+`python3 && node`)
		cmd.Env = []string{"HOME=" + home, "PATH=" + sys}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "python\n"+want+"\n" {
			t.Fatal(string(out), err)
		}
		if err := os.WriteFile(filepath.Join(sys, "node"), []byte("#!/bin/sh\necho system\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
}
