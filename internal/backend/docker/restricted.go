package docker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

// A command must never inherit the network namespace, processes, environment or
// other mounts of a less restricted command in the owner's interactive slot.
func (b *Backend) restrictedTarget(ctx context.Context, parentName string, p *policy.Profile) (string, func(), error) {
	if p.NetworkTier != policy.NetworkNone && p.NetworkTier != policy.NetworkDevSites && p.NetworkTier != policy.NetworkAll {
		return "", nil, fmt.Errorf("unsupported network tier %q", p.NetworkTier)
	}
	parent, err := b.cli.ContainerInspect(ctx, parentName)
	if err != nil {
		return "", nil, err
	}
	if parent.ContainerJSONBase == nil || parent.HostConfig == nil || parent.Image == "" {
		return "", nil, fmt.Errorf("missing sandbox configuration")
	}
	host := &container.HostConfig{
		NetworkMode: "none", CapDrop: []string{"ALL"}, AutoRemove: true,
		SecurityOpt: []string{"no-new-privileges:true"}, Runtime: b.runtime,
		Resources: container.Resources{Memory: parent.HostConfig.Memory, NanoCPUs: parent.HostConfig.NanoCPUs},
	}
	if p.NetworkTier == policy.NetworkAll {
		host.NetworkMode = "default"
		host.ExtraHosts = parent.HostConfig.ExtraHosts
	}
	for _, m := range parent.HostConfig.Mounts {
		if m.Target == "/workspace" && m.Type == mount.TypeBind && m.Source != "" {
			host.Mounts = append(host.Mounts, m)
		}
	}
	if len(host.Mounts) != 1 {
		return "", nil, fmt.Errorf("missing unique workspace bind")
	}
	cfg := &container.Config{
		Image: parent.Image, WorkingDir: "/workspace",
		Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"exec sleep 3600"},
		Labels: map[string]string{"roundpen.command": parentName},
	}
	stopProxy := func() {}
	// Only local Linux Docker can bind the daemon-side Unix socket. Remote
	// engines and older images still run isolated commands, without egress.
	if p.NetworkTier == policy.NetworkDevSites && (b.host == "" || strings.HasPrefix(b.host, "unix://")) {
		source, closeProxy, err := b.openProxy(ctx, p)
		if err != nil {
			return "", nil, err
		}
		stopProxy = closeProxy
		host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeBind, Source: source, Target: "/run/roundpen-egress.sock", ReadOnly: true})
		cfg.Env = []string{"http_proxy=" + proxyURL, "https_proxy=" + proxyURL, "HTTP_PROXY=" + proxyURL, "HTTPS_PROXY=" + proxyURL, "NO_PROXY=", "no_proxy="}
	}
	created, err := b.cli.ContainerCreate(ctx, cfg, host, nil, nil, "")
	if err != nil {
		stopProxy()
		return "", nil, fmt.Errorf("create isolated command: %w", err)
	}
	cleanup := func() {
		stopProxy()
		removeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = b.cli.ContainerRemove(removeCtx, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}
	if err := b.cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("start isolated command: %w", err)
	}
	return created.ID, cleanup, nil
}

const proxyURL = "http://127.0.0.1:18081"

// Start the relay before the tool. The command and its arguments stay separate
// from the wrapper script. The whole container is removed after this exec.
func withRelay(cmd []string) []string {
	const script = `if [ -S /run/roundpen-egress.sock ] && command -v socat >/dev/null; then
  socat TCP4-LISTEN:18081,bind=127.0.0.1,reuseaddr,fork UNIX-CONNECT:/run/roundpen-egress.sock </dev/null >/dev/null 2>&1 &
  for i in $(seq 1 50); do
    grep -q '0100007F:46A1 ' /proc/net/tcp && break
    sleep 0.04
  done
fi
exec "$@"`
	return append([]string{"/bin/sh", "-c", script, "relay"}, cmd...)
}

func (b *Backend) openProxy(ctx context.Context, p *policy.Profile) (string, func(), error) {
	// The parent is private (0700); only the socket itself is bind-mounted.
	root := os.Getenv("ROUNDPEN_DATA_ROOT")
	if root == "" {
		root = os.TempDir()
	}
	// Native deployments commonly set a relative root such as ./data.
	root, err := filepath.Abs(root)
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(root, ".egress-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "http")
	clean := func() { _ = os.RemoveAll(dir) }
	source, err := b.daemonPath(ctx, path)
	if err != nil {
		clean()
		return "", nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		clean()
		return "", nil, err
	}
	if err := os.Chmod(path, 0666); err != nil {
		_ = l.Close()
		clean()
		return "", nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	server := &http.Server{
		Handler: egressHandler{p}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return lifetime },
	}
	go func() { _ = server.Serve(l) }()
	return source, func() { cancel(); _ = server.Close(); _ = l.Close(); clean() }, nil
}

type egressHandler struct{ profile *policy.Profile }

func (h egressHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := h.profile
	if p == nil || p.NetworkTier != policy.NetworkDevSites {
		http.Error(w, "network disabled", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodConnect {
		if r.URL.Scheme == "http" && r.URL.Host == "roundpen-git.invalid" && r.Host == r.URL.Host && strings.HasPrefix(r.URL.Path, "/_git/") && p.GitProxy != nil {
			p.GitProxy(w, r, p)
			return
		}
		http.Error(w, "HTTPS only", http.StatusForbidden)
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" || strings.ContainsAny(host, "@/?#\\%") || !policy.CheckNetwork(p, "https://"+r.Host).Allowed {
		http.Error(w, "destination not allowed", http.StatusForbidden)
		return
	}
	up, err := dialPublic(r.Context(), host)
	if err != nil {
		http.Error(w, "destination unavailable", http.StatusBadGateway)
		return
	}
	defer up.Close()
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stop := context.AfterFunc(r.Context(), func() { _ = client.Close(); _ = up.Close() })
	defer stop()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	go func() { _, _ = io.Copy(up, rw.Reader); _ = up.Close() }()
	_, _ = io.Copy(client, up)
}

func dialPublic(ctx context.Context, host string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	for _, ip := range ips {
		if !policy.AddressAllowed(ip, false) {
			continue
		}
		// Do not resolve the hostname a second time after validating the address.
		c, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), "443"))
		if err == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no reachable public address")
}
