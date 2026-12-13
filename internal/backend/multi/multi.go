// Package multi attaches Docker lazily so startup can precede daemon readiness.
package multi

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/RoundpenAI/roundpen/internal/backend"
	dockerbackend "github.com/RoundpenAI/roundpen/internal/backend/docker"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/workspace"
)

// Options configure lazy engine attachment.
type Options struct {
	DockerHost    string
	DockerRuntime string
}

// Backend retries Docker attachment after failures.
type Backend struct {
	DockerHost    string
	DockerRuntime string

	mu     sync.Mutex
	docker *dockerbackend.Backend
	derr   error
}

// New configures a Docker backend without contacting the daemon.
func New(opts Options) *Backend {
	return &Backend{
		DockerHost:    opts.DockerHost,
		DockerRuntime: opts.DockerRuntime,
	}
}

// Warm attempts to connect to Docker ahead of the first request.
func (b *Backend) Warm() {
	_, _ = b.dockerEngine()
}

func (b *Backend) Name() string { return "docker" }

func (b *Backend) dockerEngine() (*dockerbackend.Backend, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.docker != nil {
		return b.docker, nil
	}
	be, err := dockerbackend.New(b.DockerHost, b.DockerRuntime)
	if err != nil {
		b.derr = err
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := be.Ping(ctx); err != nil {
		_ = be.Close()
		b.derr = err
		return nil, err
	}
	b.docker = be
	b.derr = nil
	return be, nil
}

func (b *Backend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.docker == nil {
		return nil
	}
	err := b.docker.Close()
	b.docker = nil
	return err
}

func (b *Backend) Create(ctx context.Context, opts backend.CreateOpts) (string, error) {
	for _, slot := range []string{opts.Slot, opts.Env["ROUNDPEN_SLOT"]} {
		if slot = strings.TrimSpace(slot); slot != "" && !strings.EqualFold(slot, "agent") {
			return "", fmt.Errorf("unsupported sandbox slot %q: only agent is available", slot)
		}
	}
	if engine := strings.TrimSpace(opts.Engine); engine != "" && !strings.EqualFold(engine, "docker") {
		return "", fmt.Errorf("unsupported sandbox engine %q: use docker", engine)
	}
	if config.IsLegacyDiskImage(opts.Image) {
		return "", fmt.Errorf("sandbox image must be an OCI reference")
	}
	eng, err := b.dockerEngine()
	if err != nil {
		return "", err
	}
	return eng.Create(ctx, opts)
}

func (b *Backend) Start(ctx context.Context, sandboxID string) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.Start(ctx, sandboxID)
}

func (b *Backend) Stop(ctx context.Context, sandboxID string) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.Stop(ctx, sandboxID)
}

func (b *Backend) Remove(ctx context.Context, sandboxID string) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.Remove(ctx, sandboxID)
}

func (b *Backend) Exec(ctx context.Context, sandboxID string, opts backend.ExecOpts) (*backend.ExecResult, error) {
	eng, err := b.dockerEngine()
	if err != nil {
		return nil, err
	}
	return eng.Exec(ctx, sandboxID, opts)
}

func (b *Backend) Logs(ctx context.Context, sandboxID string) (io.ReadCloser, error) {
	eng, err := b.dockerEngine()
	if err != nil {
		return nil, err
	}
	return eng.Logs(ctx, sandboxID)
}

func (b *Backend) Dial(ctx context.Context, sandboxID string, destPort int) (net.Conn, error) {
	eng, err := b.dockerEngine()
	if err != nil {
		return nil, err
	}
	return eng.Dial(ctx, sandboxID, destPort)
}

func (b *Backend) AttachPTY(ctx context.Context, sandboxID, sessionKey string, opts backend.PTYOpts, stdin io.Reader, stdout io.Writer) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.AttachPTY(ctx, sandboxID, sessionKey, opts, stdin, stdout)
}

func (b *Backend) ResizePTY(ctx context.Context, sandboxID, sessionKey string, rows, cols uint16) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.ResizePTY(ctx, sandboxID, sessionKey, rows, cols)
}

func (b *Backend) AttachExec(ctx context.Context, sandboxID string, opts backend.AttachExecOpts, stdin io.Reader, stdout, stderr io.Writer) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.AttachExec(ctx, sandboxID, opts, stdin, stdout, stderr)
}

func (b *Backend) CopyToWorkspace(ctx context.Context, sandboxID, destRel string, r io.Reader) error {
	eng, err := b.dockerEngine()
	if err != nil {
		return err
	}
	return eng.CopyToWorkspace(ctx, sandboxID, destRel, r)
}

func (b *Backend) CopyFromWorkspace(ctx context.Context, sandboxID, srcRel string) (io.ReadCloser, error) {
	eng, err := b.dockerEngine()
	if err != nil {
		return nil, err
	}
	return eng.CopyFromWorkspace(ctx, sandboxID, srcRel)
}

func (b *Backend) ListWorkspaceDir(ctx context.Context, sandboxID, rel string) ([]workspace.DirEntry, error) {
	eng, err := b.dockerEngine()
	if err != nil {
		return nil, err
	}
	return eng.ListWorkspaceDir(ctx, sandboxID, rel)
}

// DockerErr is the last docker attach error (for capability probes).
func (b *Backend) DockerErr() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.derr
}

// HasDocker reports whether Docker ping succeeded.
func (b *Backend) HasDocker() bool {
	_, err := b.dockerEngine()
	return err == nil
}

// HasImage reports whether an OCI image ref is already present locally.
func (b *Backend) HasImage(ctx context.Context, ref string) (bool, error) {
	if config.IsLegacyDiskImage(ref) {
		return false, fmt.Errorf("sandbox image must be an OCI reference")
	}
	be, err := b.dockerEngine()
	if err != nil {
		return false, err
	}
	return be.HasImage(ctx, ref)
}
