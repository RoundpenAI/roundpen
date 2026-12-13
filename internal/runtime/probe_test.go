package runtime

import (
	"context"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/config"
)

func TestNormalizeAndEngineOfImage(t *testing.T) {
	if NormalizeEngine(" Docker ") != EngineDocker {
		t.Fatal("docker")
	}
	if NormalizeEngine("kern") != "" {
		t.Fatal("kern must be removed")
	}
	if EngineOfImage("images/x.QCOW2") != "" {
		t.Fatal("legacy disk must not map to Docker")
	}
	if EngineOfImage("python:3.12") != EngineDocker {
		t.Fatal("oci")
	}
}

func TestRequireBrowser(t *testing.T) {
	p := &Probe{}
	n := AsNotReady(p.RequireBrowser())
	if n == nil || n.Engine != "cdp" || len(n.Setup) != 1 || n.Setup[0].Command != "" {
		t.Fatalf("expected browser configuration instructions, got %+v", n)
	}
	p.Cfg = &config.Config{CDP: config.CDPConfig{Provider: "remote", Endpoint: "wss://browser.example.test"}}
	if err := p.RequireBrowser(); err != nil {
		t.Fatal(err)
	}
	p.BrowserConfigured = func() bool { return false }
	if err := p.RequireBrowser(); err == nil {
		t.Fatal("live browser settings must take precedence")
	}
}

func TestSnapshotDockerNotReady(t *testing.T) {
	p := &Probe{Cfg: nil, DockerReady: false, DockerErr: "cannot ping"}
	snap := p.Snapshot()
	if snap.DockerReady {
		t.Fatal("docker should not be ready")
	}
	if len(snap.Missing) == 0 || len(snap.Setup) == 0 {
		t.Fatalf("missing=%v setup=%v", snap.Missing, snap.Setup)
	}
	if snap.AgentImage == "" {
		t.Fatal("agent image ref required")
	}
}

func TestSnapshotDockerReadyImageLocal(t *testing.T) {
	p := &Probe{DockerReady: true, HasImage: func(_ context.Context, _ string) bool { return true }}
	snap := p.Snapshot()
	if !snap.DockerReady || !snap.ImageLocal {
		t.Fatalf("snap=%+v", snap)
	}
	if len(snap.Missing) != 0 || len(snap.Setup) != 0 {
		t.Fatalf("missing=%v setup=%v", snap.Missing, snap.Setup)
	}
}

func TestMissingAgentImageSetup(t *testing.T) {
	for image, command := range map[string]string{
		"":                                       "make code-agent-image",
		"project-code-agent:local":               "docker compose build code-agent",
		"registry.example/acme-code-agent:local": "docker pull registry.example/acme-code-agent:local",
	} {
		p := &Probe{DockerReady: true, Cfg: &config.Config{AgentImage: image}}
		if got := p.Snapshot(); len(got.Setup) == 0 || got.Setup[0].Command != command {
			t.Errorf("image %q: unexpected setup %v", image, got.Setup)
		}
	}
}

func TestRequireAgentDockerNotReady(t *testing.T) {
	p := &Probe{DockerReady: false, DockerErr: "no daemon"}
	err := p.RequireAgent("docker")
	n := AsNotReady(err)
	if n == nil || n.Engine != EngineDocker {
		t.Fatalf("err=%v", err)
	}
	if len(n.Setup) == 0 {
		t.Fatal("expected setup")
	}
}
