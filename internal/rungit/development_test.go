package rungit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/devenv"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

type devGuest struct {
	testWorkspace
	root string
}

// Replace only the guest cache path. The production argv, shell launcher,
// interpreter isolation and JSON round trip are exercised unchanged.
func (w devGuest) Exec(ctx context.Context, id string, r sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	r.Cmd[4] = w.root
	return w.testWorkspace.Exec(ctx, id, r)
}

func TestDevelopmentPolicy(t *testing.T) {
	s := &Service{}
	r := devenv.Request{Repository: "."}
	check := func(want error) {
		t.Helper()
		if _, err := s.Development(t.Context(), "user", "session", r, false); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	check(ErrAccess)
	r.Repository = "../hidden"
	check(ErrInvalid)
	r.Repository = "."
	r.Template = "curl"
	check(ErrInvalid)
	r.Template = ""
	r.Projects = []string{"../../etc"}
	check(ErrInvalid)
	r.Projects = nil
	guest := testWorkspace{t.TempDir(), t}
	s.Exec, s.Slots = guest, guest
	s.Policy = func(context.Context, string, string) (*policy.Profile, error) { return &policy.Profile{}, nil }
	check(ErrAccess)
	if _, err := s.Development(t.Context(), "user", "session", r, true); !errors.Is(err, ErrInvalid) {
		t.Fatal("preparation without a prior plan")
	}
}

func TestDevelopmentInspection(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("image Python required")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	guest := devGuest{testWorkspace{dir, t}, filepath.Join(t.TempDir(), "dev")}
	s := &Service{Exec: guest, Slots: guest, DevMirror: "cn", Policy: func(context.Context, string, string) (*policy.Profile, error) {
		return &policy.Profile{Capabilities: policy.Caps{Shell: true}, NetworkTier: policy.NetworkNone}, nil
	}}
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".git/HEAD", "")
	write("go.mod", "module demo\ngo 1.22.0\ntoolchain go1.24.2\n")
	write("ui/.nvmrc", "20")
	write("ui/package.json", `{"engines":{"node":">=22"},"packageManager":"pnpm@10.0.0","scripts":{"postinstall":"touch wrong"}}`)
	write("ml/pyproject.toml", "[project]\nrequires-python = '>=3.10,<3.13'\n")
	write("ml/requirements.txt", "")
	write("core/rust-toolchain.toml", "[toolchain]\nchannel = '1.85.0'")
	write("node_modules/fake/package.json", "{}")
	write("other/.git/HEAD", "")
	write("other/package.json", "{}")
	if err := os.Symlink("ml", filepath.Join(dir, "ignored")); err != nil {
		t.Fatal(err)
	}
	req := devenv.Request{Repository: "."}
	run := func(prepare bool) *devenv.Report {
		t.Helper()
		report, err := s.Development(t.Context(), "user", "session", req, prepare)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	plan := run(false)
	if !plan.Offline || plan.Mirror != "cn" || len(plan.Projects) != 4 || plan.Persistent {
		t.Fatalf("plan: %+v", plan)
	}
	for i, id := range []string{"go", "rust", "python", "node"} {
		if plan.Projects[i].Tools[0].ID != id {
			t.Fatalf("%+v", plan.Projects[i])
		}
	}
	if p := plan.Projects[3]; p.Tools[0].Status != "conflict" || p.Tools[1].Required != "10.0.0" || p.Dependencies[0] != "pnpm install" {
		t.Fatal(p)
	}
	if !strings.Contains(plan.Projects[0].Tools[0].Required, "1.24.2") {
		t.Fatal(plan.Projects[0])
	}
	if _, err := os.Stat(guest.root); !os.IsNotExist(err) {
		t.Fatal("inspection wrote cache")
	}
	req.Revision = plan.Revision
	req.Projects = []string{"ml"}
	write("ml/.python-version", "3.12.998")
	if r := run(true); r.Error != "changed" {
		t.Fatalf("accepted a stale plan: %+v", r)
	}
	req.Revision = run(false).Revision
	if r := run(true); r.Projects[2].Tools[0].Error != "offline" {
		t.Fatal(r)
	}
	req.Repository = "ignored"
	if r := run(false); r.Error != "path" {
		t.Fatal("followed symlink")
	}
}
