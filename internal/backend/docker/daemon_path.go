package docker

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// daemonPath translates a control-plane path into a bind source on the Docker
// daemon. Compose mounts a named volume in roundpend, but bind sources are
// resolved on the daemon's host. Mount only the requested subtree in an Agent.
func (b *Backend) daemonPath(ctx context.Context, localPath string) (string, error) {
	name := os.Getenv("ROUNDPEN_DOCKER_DATA_VOLUME")
	if name == "" {
		// Native and SSH workspaces already use daemon-side paths.
		return localPath, nil
	}
	root := os.Getenv("ROUNDPEN_DATA_ROOT")
	rel, err := filepath.Rel(root, localPath)
	if err != nil || !filepath.IsAbs(root) || !filepath.IsLocal(rel) || rel == "." {
		return "", fmt.Errorf("bind source %q must be below the configured data root", localPath)
	}
	vol, err := b.cli.VolumeInspect(ctx, name)
	if err != nil {
		return "", fmt.Errorf("inspect Docker data volume %q: %w", name, err)
	}
	if vol.Driver != "local" || !filepath.IsAbs(vol.Mountpoint) || filepath.Clean(vol.Mountpoint) == "/" {
		return "", fmt.Errorf("Docker data volume %q requires a local mountpoint", name)
	}
	return filepath.Join(vol.Mountpoint, rel), nil
}

// Linux Docker needs an explicit host-gateway alias for Agent callbacks.
func gatewayHosts(rawURL string) []string {
	u, err := url.Parse(rawURL)
	if err == nil && strings.EqualFold(u.Hostname(), "host.docker.internal") {
		return []string{"host.docker.internal:host-gateway"}
	}
	return nil
}
