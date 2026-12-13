package multi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/backend"
)

func TestRejectUnsupportedSandboxBeforeDocker(t *testing.T) {
	b := New(Options{DockerHost: "invalid-host"})
	for _, opts := range []backend.CreateOpts{
		{Slot: " browser ", Image: "alpine"},
		{Slot: "mobile"},
		{Slot: "agent", Env: map[string]string{"ROUNDPEN_SLOT": "browser"}},
		{Slot: "agent", Image: "old/disk.QCOW2"},
		{Engine: "obsolete", Image: "alpine"},
	} {
		if _, err := b.Create(context.Background(), opts); err == nil || b.DockerErr() != nil {
			t.Fatalf("Create(%+v): got %v, Docker error %v", opts, err, b.DockerErr())
		}
	}
	if _, err := b.HasImage(context.Background(), "old/disk.qcow2"); err == nil || b.DockerErr() != nil {
		t.Fatalf("unexpected disk image probe: %v, Docker error %v", err, b.DockerErr())
	}
}

func TestRetryDockerAttachment(t *testing.T) {
	b := New(Options{DockerHost: "invalid-host"})
	defer b.Close()
	if b.DockerErr() != nil {
		t.Fatal("New must not attach eagerly")
	}
	if _, err := b.Exec(context.Background(), "agent", backend.ExecOpts{}); err == nil || b.DockerErr() == nil {
		t.Fatal("expected a Docker attachment error")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_ping" {
			t.Errorf("unexpected Docker request: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	b.DockerHost = "tcp://" + strings.TrimPrefix(server.URL, "http://")
	if !b.HasDocker() || b.DockerErr() != nil {
		t.Fatalf("retry failed: %v", b.DockerErr())
	}
}
