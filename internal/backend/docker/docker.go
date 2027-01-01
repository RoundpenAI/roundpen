package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/cli/cli/connhelper"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/jsonmessage"
	"github.com/docker/docker/pkg/stdcopy"
	"golang.org/x/sync/singleflight"

	"github.com/RoundpenAI/roundpen/internal/backend"
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/workspace"
)

// Backend talks to a local or remote Docker Engine.
// Remote hosts should use ssh://user@host (requires SSH key auth and a remote docker CLI).
type Backend struct {
	cli     *client.Client
	runtime string
	host    string // original DOCKER_HOST (for Dial over ssh://)

	ptyMu sync.Mutex
	ptys  map[string]string // sessionKey -> exec ID

	// imagePulls dedupes concurrent pulls of the same ref (fresh install +
	// first browser_navigate often race the same multi-GB download).
	imagePulls singleflight.Group
	guestUsers sync.Map // sandbox ID -> *sync.Once, invalidated on replacement

	// Image pull fallbacks when the primary registry is unreachable (e.g. ghcr.io in CN).
	imageMirrors          []string
	disableBuiltinMirrors bool
	// mirrorRaceDelay: after this, race the first mirror while the official
	// pull is still running (handles "reachable but very slow"). 0 disables
	// racing (fail-then-fallback only). Unset → defaultMirrorRaceDelay.
	mirrorRaceDelay    time.Duration
	mirrorRaceDelaySet bool
}

// New connects to Docker. host may be empty for the SDK default.
// Supported examples: unix:///var/run/docker.sock, ssh://user@host.
func New(host, runtime string) (*Backend, error) {
	opts := []client.Opt{client.WithAPIVersionNegotiation()}
	if host != "" {
		helper, err := connhelper.GetConnectionHelper(host)
		if err != nil {
			return nil, fmt.Errorf("docker host %q: %w", host, err)
		}
		if helper != nil {
			httpClient := &http.Client{
				Transport: &http.Transport{
					DialContext: helper.Dialer,
				},
			}
			opts = append(opts,
				client.WithHTTPClient(httpClient),
				client.WithHost(helper.Host),
				client.WithDialContext(helper.Dialer),
			)
		} else {
			opts = append(opts, client.WithHost(host))
		}
	}
	cli, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, err
	}
	return &Backend{cli: cli, runtime: runtime, host: host, ptys: make(map[string]string)}, nil
}

// SetImageMirrors configures pull fallbacks (ROUNDPEN_IMAGE_MIRRORS).
func (b *Backend) SetImageMirrors(custom []string, disableBuiltin bool) {
	if b == nil {
		return
	}
	b.imageMirrors = append([]string(nil), custom...)
	b.disableBuiltinMirrors = disableBuiltin
}

// SetMirrorRaceDelay sets how long to wait on the official pull before also
// trying a mirror in parallel. Pass 0 to disable racing.
func (b *Backend) SetMirrorRaceDelay(d time.Duration) {
	if b == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	b.mirrorRaceDelay = d
	b.mirrorRaceDelaySet = true
}

// Close releases the Docker client.
func (b *Backend) Close() error {
	if b.cli == nil {
		return nil
	}
	return b.cli.Close()
}

func (b *Backend) Name() string { return "docker" }

func containerName(sandboxID string) string {
	return "roundpen-" + sandboxID
}

func (b *Backend) Create(ctx context.Context, opts backend.CreateOpts) (string, error) {
	if opts.Image == "" {
		return "", fmt.Errorf("image is required")
	}
	if err := b.ensureImage(ctx, opts.Image); err != nil {
		return "", err
	}

	b.guestUsers.Delete(opts.SandboxID)
	cfg, hostCfg := b.containerConfigs(opts)
	name := containerName(opts.SandboxID)
	resp, err := b.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, name)
	if err == nil {
		return resp.ID, nil
	}
	if !isNameConflict(err) {
		return "", fmt.Errorf("container create: %w", err)
	}
	id, resolveErr := b.resolveNameConflict(ctx, name, opts, cfg, hostCfg)
	if resolveErr != nil {
		return "", resolveErr
	}
	return id, nil
}

func (b *Backend) containerConfigs(opts backend.CreateOpts) (*container.Config, *container.HostConfig) {
	env := make([]string, 0, len(opts.Env))
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}

	// PID 1 is sleep infinity and reaps nothing: without an init, processes
	// orphaned by detached exec sessions (background Bash jobs) linger as
	// zombies. docker-init also forwards stop signals to the real process.
	withInit := true
	hostCfg := &container.HostConfig{
		Init:   &withInit,
		Mounts: []mount.Mount{},
		Resources: container.Resources{
			Memory: opts.MemoryLimit,
		},
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges:true"},
	}
	if opts.MountDir != "" {
		hostCfg.Mounts = append(hostCfg.Mounts, mount.Mount{
			Type:   mount.TypeBind,
			Source: opts.MountDir,
			Target: "/workspace",
		})
	}
	if opts.HomeMount != "" {
		hostCfg.Mounts = append(hostCfg.Mounts, mount.Mount{
			Type:   mount.TypeBind,
			Source: opts.HomeMount,
			Target: "/home/roundpen",
		})
	}
	if b.runtime != "" {
		hostCfg.Runtime = b.runtime
	}
	if opts.CPULimit > 0 {
		hostCfg.NanoCPUs = int64(opts.CPULimit * 1e9)
	}

	cfg := &container.Config{
		Image: opts.Image,
		Env:   env,
		Labels: map[string]string{
			"roundpen.sandbox_id": opts.SandboxID,
		},
		User: opts.User,
	}
	if opts.UseImageCmd {
		// Keep the image ENTRYPOINT/CMD (template snapshot with init script) and
		// its own WORKDIR: commands may be relative to it (e.g. browserless runs
		// ./scripts/start.sh from /usr/src/app) and break if cwd is overridden.
	} else {
		cfg.Cmd = []string{"sleep", "infinity"}
		// Sleep-infinity sandboxes carry no meaningful image workdir; anchor
		// them to the bind-mounted workspace.
		cfg.WorkingDir = "/workspace"
	}
	return cfg, hostCfg
}

// resolveNameConflict reuses an orphan Roundpen container with the same
// sandbox id (typical after a DB reset), or replaces incompatible leftovers.
func (b *Backend) resolveNameConflict(
	ctx context.Context,
	name string,
	opts backend.CreateOpts,
	cfg *container.Config,
	hostCfg *container.HostConfig,
) (string, error) {
	info, err := b.cli.ContainerInspect(ctx, name)
	if err != nil {
		return "", fmt.Errorf("container create: %w", err)
	}
	if canReuseContainer(info, opts) {
		return info.ID, nil
	}
	if err := b.Remove(ctx, opts.SandboxID); err != nil {
		return "", fmt.Errorf("container create: replace %q: %w", name, err)
	}
	resp, err := b.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, name)
	if err != nil {
		return "", fmt.Errorf("container create: %w", err)
	}
	return resp.ID, nil
}

func canReuseContainer(info types.ContainerJSON, opts backend.CreateOpts) bool {
	label := ""
	image := ""
	if info.Config != nil {
		if info.Config.Labels != nil {
			label = info.Config.Labels["roundpen.sandbox_id"]
		}
		image = info.Config.Image
	}
	if label != opts.SandboxID {
		return false
	}
	// Image ref drift (agent upgrade) → recreate; Config.Image is the ref
	// passed at create time for our sandboxes.
	if opts.Image != "" && image != "" && image != opts.Image {
		return false
	}
	if opts.MountDir != "" {
		got := workspaceMountSource(info)
		if got != "" && filepath.Clean(got) != filepath.Clean(opts.MountDir) {
			return false
		}
	}
	gotHome := homeMountSource(info)
	if opts.HomeMount == "" && gotHome == "" {
		return true
	}
	if filepath.Clean(gotHome) != filepath.Clean(opts.HomeMount) {
		return false
	}
	// Agent home mounts need HOME=/home/roundpen so git finds injected
	// credentials when the process UID has no passwd entry. Older containers
	// lack that env — refuse reuse so create rebuilds them.
	if opts.HomeMount != "" && !containerHasEnv(info, "HOME", "/home/roundpen") {
		return false
	}
	return true
}

func containerHasEnv(info types.ContainerJSON, key, want string) bool {
	if info.Config == nil {
		return false
	}
	prefix := key + "="
	for _, e := range info.Config.Env {
		if strings.HasPrefix(e, prefix) && e[len(prefix):] == want {
			return true
		}
	}
	return false
}

func isNameConflict(err error) bool {
	if err == nil {
		return false
	}
	if errdefs.IsConflict(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already in use")
}

func workspaceMountSource(info types.ContainerJSON) string {
	return mountSource(info, "/workspace")
}

func homeMountSource(info types.ContainerJSON) string {
	return mountSource(info, "/home/roundpen")
}

func mountSource(info types.ContainerJSON, dest string) string {
	for _, m := range info.Mounts {
		if m.Destination == dest {
			return m.Source
		}
	}
	return ""
}

const (
	imagePullTimeout       = 30 * time.Minute
	defaultMirrorRaceDelay = 15 * time.Second
)

// EnsureLocalImage pulls ref when it is not already present locally.
// Concurrent callers for the same ref share one pull.
func (b *Backend) EnsureLocalImage(ctx context.Context, ref string) error {
	return b.ensureImage(ctx, ref)
}

func (b *Backend) ensureImage(ctx context.Context, ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("image ref is empty")
	}
	_, _, err := b.cli.ImageInspectWithRaw(ctx, ref)
	if err == nil {
		return nil
	}
	ch := b.imagePulls.DoChan(ref, func() (any, error) {
		// Detach from the caller's cancel so one timed-out tool call cannot
		// abort a shared pull that other waiters still need.
		pullCtx, cancel := context.WithTimeout(context.Background(), imagePullTimeout)
		defer cancel()
		return nil, b.pullImage(pullCtx, ref)
	})
	select {
	case <-ctx.Done():
		return fmt.Errorf("image pull %s: %w", ref, ctx.Err())
	case res := <-ch:
		return res.Err
	}
}

func (b *Backend) pullImage(ctx context.Context, ref string) error {
	_, _, err := b.cli.ImageInspectWithRaw(ctx, ref)
	if err == nil {
		return nil
	}
	return b.pullImageWithMirrors(ctx, ref)
}

func (b *Backend) effectiveMirrorRaceDelay() time.Duration {
	if b != nil && b.mirrorRaceDelaySet {
		return b.mirrorRaceDelay
	}
	return defaultMirrorRaceDelay
}

// pullImageWithMirrors contacts the official registry, then mirrors.
// When mirrors exist and racing is enabled, the first mirror is started in
// parallel after a short delay so a reachable-but-very-slow ghcr.io does not
// block install for the full pull budget.
func (b *Backend) pullImageWithMirrors(ctx context.Context, ref string) error {
	candidates := pullCandidates(ref, b.imageMirrors, b.disableBuiltinMirrors)
	if len(candidates) == 0 {
		return fmt.Errorf("image pull %s: no candidates", ref)
	}

	preferredMu.Lock()
	pref := preferredPull[ref]
	preferredMu.Unlock()
	if pref != "" && pref != ref {
		if err := b.pullOneImage(ctx, pref); err == nil {
			return b.acceptPulledImage(ctx, ref, pref)
		}
		preferredMu.Lock()
		delete(preferredPull, ref)
		preferredMu.Unlock()
	}

	var mirrors []string
	for _, c := range candidates {
		if c == ref || c == pref {
			continue
		}
		mirrors = append(mirrors, c)
	}
	delay := b.effectiveMirrorRaceDelay()
	if delay == 0 || len(mirrors) == 0 {
		return b.pullSequential(ctx, ref, append([]string{ref}, mirrors...))
	}
	return b.pullPrimaryWithMirrorRace(ctx, ref, mirrors, delay)
}

func (b *Backend) pullSequential(ctx context.Context, logical string, candidates []string) error {
	var errs []string
	for _, candidate := range candidates {
		if err := b.pullOneImage(ctx, candidate); err != nil {
			errs = append(errs, candidate+": "+err.Error())
			continue
		}
		return b.acceptPulledImage(ctx, logical, candidate)
	}
	if len(errs) == 0 {
		return fmt.Errorf("image pull %s: no candidates", logical)
	}
	return fmt.Errorf("image pull %s: all sources failed: %s", logical, strings.Join(errs, "; "))
}

func (b *Backend) pullPrimaryWithMirrorRace(ctx context.Context, primary string, mirrors []string, delay time.Duration) error {
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type outcome struct {
		ref string
		err error
	}
	results := make(chan outcome, 2)

	go func() {
		results <- outcome{primary, b.pullOneImage(raceCtx, primary)}
	}()

	timer := time.NewTimer(delay)
	defer timer.Stop()

	var (
		errs          []string
		pending       = 1
		mirrorStarted bool
		firstMirror   = mirrors[0]
		rest          = mirrors[1:]
	)

	for pending > 0 {
		select {
		case <-ctx.Done():
			return fmt.Errorf("image pull %s: %w", primary, ctx.Err())
		case <-timer.C:
			if mirrorStarted {
				continue
			}
			mirrorStarted = true
			pending++
			go func() {
				results <- outcome{firstMirror, b.pullOneImage(raceCtx, firstMirror)}
			}()
		case out := <-results:
			pending--
			if out.err == nil {
				cancel()
				return b.acceptPulledImage(ctx, primary, out.ref)
			}
			errs = append(errs, out.ref+": "+out.err.Error())
		}
	}

	seq := mirrors
	if mirrorStarted {
		seq = rest
	}
	for _, m := range seq {
		if err := b.pullOneImage(ctx, m); err != nil {
			errs = append(errs, m+": "+err.Error())
			continue
		}
		return b.acceptPulledImage(ctx, primary, m)
	}
	return fmt.Errorf("image pull %s: all sources failed: %s", primary, strings.Join(errs, "; "))
}

func (b *Backend) acceptPulledImage(ctx context.Context, logical, pulled string) error {
	if pulled == logical {
		return nil
	}
	if err := b.cli.ImageTag(ctx, pulled, logical); err != nil {
		return fmt.Errorf("image tag %s -> %s: %w", pulled, logical, err)
	}
	rememberPreferredPull(logical, pulled)
	return nil
}

func (b *Backend) pullOneImage(ctx context.Context, ref string) error {
	rc, err := b.cli.ImagePull(ctx, ref, types.ImagePullOptions{})
	if err != nil {
		return err
	}
	defer rc.Close()
	// Mid-stream failures arrive as JSON messages with HTTP 200.
	return jsonmessage.DisplayJSONMessagesStream(rc, io.Discard, 0, false, nil)
}

// HasImage reports whether ref is present in the local image store.
func (b *Backend) HasImage(ctx context.Context, ref string) (bool, error) {
	if strings.TrimSpace(ref) == "" {
		return false, fmt.Errorf("image ref is empty")
	}
	_, _, err := b.cli.ImageInspectWithRaw(ctx, ref)
	if err == nil {
		return true, nil
	}
	if client.IsErrNotFound(err) {
		return false, nil
	}
	return false, err
}

func (b *Backend) Start(ctx context.Context, sandboxID string) error {
	err := b.cli.ContainerStart(ctx, containerName(sandboxID), container.StartOptions{})
	if err == nil || errdefs.IsNotModified(err) {
		return nil
	}
	if client.IsErrNotFound(err) && strings.Contains(strings.ToLower(err.Error()), "no such container:") {
		return fmt.Errorf("%w: %w", backend.ErrContainerMissing, err)
	}
	// Some daemons still surface "already started" as a conflict.
	if errdefs.IsConflict(err) || strings.Contains(strings.ToLower(err.Error()), "already started") {
		return nil
	}
	return err
}

// Running reports whether the sandbox container is up.
func (b *Backend) Running(ctx context.Context, sandboxID string) (bool, error) {
	info, err := b.cli.ContainerInspect(ctx, containerName(sandboxID))
	if err != nil {
		if client.IsErrNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return info.State != nil && info.State.Running, nil
}

// refreshChanged reports whether a pulled image differs from the local copy.
// A missing or unreadable digest on either side reports true (treated as
// changed), so the caller rebuilds rather than stranding the old image.
func refreshChanged(local, pulled string, hadLocal bool) bool {
	if !hadLocal || local == "" || pulled == "" {
		return true
	}
	return local != pulled
}

// RefreshImage pulls ref and reports whether the local image digest changed.
// The returned digest is the post-pull digest; an empty digest means the
// local image is unknown. When the ref cannot be pulled (locally built tags
// like roundpen-code-agent:local, images removed upstream) an existing local
// copy is kept so the upgrade path still works; rebuilds of local images are
// picked up with a forced respawn.
func (b *Backend) RefreshImage(ctx context.Context, ref string) (bool, string, error) {
	if strings.TrimSpace(ref) == "" {
		return false, "", fmt.Errorf("image ref is empty")
	}
	local, hadLocal := b.imageDigest(ctx, ref)
	if err := b.pullImageWithMirrors(ctx, ref); err != nil {
		if hadLocal {
			return false, local, nil
		}
		return false, "", err
	}
	pulled, _ := b.imageDigest(ctx, ref)
	return refreshChanged(local, pulled, hadLocal), pulled, nil
}

// imageDigest returns the repo digest of a local image, falling back to its ID.
func (b *Backend) imageDigest(ctx context.Context, ref string) (string, bool) {
	info, _, err := b.cli.ImageInspectWithRaw(ctx, ref)
	if err != nil {
		return "", false
	}
	if len(info.RepoDigests) > 0 {
		return info.RepoDigests[0], true
	}
	return info.ID, true
}

func (b *Backend) Stop(ctx context.Context, sandboxID string) error {
	timeout := 10
	return b.cli.ContainerStop(ctx, containerName(sandboxID), container.StopOptions{Timeout: &timeout})
}

func (b *Backend) Remove(ctx context.Context, sandboxID string) error {
	defer b.guestUsers.Delete(sandboxID)
	name := containerName(sandboxID)
	_ = b.cli.ContainerStop(ctx, name, container.StopOptions{})
	err := b.cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && client.IsErrNotFound(err) {
		return nil
	}
	return err
}

func (b *Backend) Exec(ctx context.Context, sandboxID string, opts backend.ExecOpts) (*backend.ExecResult, error) {
	cmd := opts.Cmd
	if len(cmd) == 0 {
		return nil, fmt.Errorf("cmd is required")
	}
	workdir := opts.WorkDir
	if workdir == "" {
		workdir = "/workspace"
	}
	env := make([]string, 0, len(opts.Env))
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}

	execCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	if opts.Env["HOME"] == guestHome {
		b.ensureGuestIdentity(execCtx, sandboxID)
	}
	createResp, err := b.cli.ContainerExecCreate(execCtx, containerName(sandboxID), types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Env:          env,
		WorkingDir:   workdir,
		Cmd:          cmd,
	})
	if err != nil {
		return nil, mapExecErr("exec create", err)
	}

	attach, err := b.cli.ContainerExecAttach(execCtx, createResp.ID, types.ExecStartCheck{})
	if err != nil {
		return nil, mapExecErr("exec attach", err)
	}
	defer attach.Close()
	// The hijacked connection is not tied to execCtx; close it on cancellation
	// so a stopped command stops blocking StdCopy. The in-container process
	// keeps running — the exec API cannot signal it.
	stopOnCancel := context.AfterFunc(execCtx, func() { attach.Close() })
	defer stopOnCancel()

	var stdout, stderr strings.Builder
	var outWriter, errWriter io.Writer = &stdout, &stderr
	if opts.Preview != nil {
		outWriter = io.MultiWriter(&stdout, opts.Preview)
		errWriter = io.MultiWriter(&stderr, opts.Preview)
	}
	_, err = stdcopy.StdCopy(outWriter, errWriter, attach.Reader)
	if err != nil {
		if execCtx.Err() != nil {
			return nil, fmt.Errorf("exec canceled: %w", execCtx.Err())
		}
		return nil, fmt.Errorf("exec copy: %w", err)
	}

	inspect, err := b.cli.ContainerExecInspect(ctx, createResp.ID)
	if err != nil {
		return nil, fmt.Errorf("exec inspect: %w", err)
	}
	out := &backend.ExecResult{
		ExitCode: inspect.ExitCode,
		Stdout:   []byte(stdout.String()),
		Stderr:   []byte(stderr.String()),
	}
	if backend.LooksLikeStaleWorkspaceMount(nil, out.ExitCode, out.Stdout, out.Stderr) {
		return nil, fmt.Errorf("%w: docker exec exit %d", backend.ErrStaleWorkspaceMount, out.ExitCode)
	}
	return out, nil
}

func mapExecErr(op string, err error) error {
	if backend.IsStaleWorkspaceMount(err) {
		return fmt.Errorf("%s: %w", op, err)
	}
	if backend.LooksLikeStaleWorkspaceMount(err, 0, nil, nil) {
		return fmt.Errorf("%s: %w: %v", op, backend.ErrStaleWorkspaceMount, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (b *Backend) Logs(ctx context.Context, sandboxID string) (io.ReadCloser, error) {
	return b.cli.ContainerLogs(ctx, containerName(sandboxID), container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       "200",
	})
}

// Ping checks Docker connectivity.
func (b *Backend) Ping(ctx context.Context) error {
	_, err := b.cli.Ping(ctx)
	return err
}

func (b *Backend) containerIP(ctx context.Context, sandboxID string) (string, error) {
	insp, err := b.cli.ContainerInspect(ctx, containerName(sandboxID))
	if err != nil {
		return "", err
	}
	if insp.NetworkSettings == nil {
		return "", fmt.Errorf("container has no network settings")
	}
	if ip := insp.NetworkSettings.IPAddress; ip != "" {
		return ip, nil
	}
	for _, n := range insp.NetworkSettings.Networks {
		if n != nil && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}
	return "", fmt.Errorf("container has no IP address")
}

func (b *Backend) Dial(ctx context.Context, sandboxID string, destPort int) (net.Conn, error) {
	if destPort <= 0 || destPort > 65535 {
		return nil, fmt.Errorf("invalid port %d", destPort)
	}
	ip, err := b.containerIP(ctx, sandboxID)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(destPort))

	if strings.HasPrefix(b.host, "ssh://") {
		return dialSSHTunnel(ctx, b.host, addr)
	}

	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

func dialSSHTunnel(ctx context.Context, dockerHost, dest string) (net.Conn, error) {
	tg, err := config.ParseSSHURL(dockerHost)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=30",
		"-W", dest,
		tg.String(),
	}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return &sshTunnelConn{
		stdin:  stdin,
		stdout: stdout,
		cmd:    cmd,
	}, nil
}

type sshTunnelConn struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cmd    *exec.Cmd
}

func (c *sshTunnelConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *sshTunnelConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }
func (c *sshTunnelConn) Close() error {
	_ = c.stdin.Close()
	_ = c.stdout.Close()
	_ = c.cmd.Process.Kill()
	_, _ = c.cmd.Process.Wait()
	return nil
}
func (c *sshTunnelConn) LocalAddr() net.Addr                { return pipeAddr("ssh-local") }
func (c *sshTunnelConn) RemoteAddr() net.Addr               { return pipeAddr("ssh-remote") }
func (c *sshTunnelConn) SetDeadline(t time.Time) error      { return nil }
func (c *sshTunnelConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *sshTunnelConn) SetWriteDeadline(t time.Time) error { return nil }

type pipeAddr string

func (a pipeAddr) Network() string { return "ssh" }
func (a pipeAddr) String() string  { return string(a) }

func (b *Backend) AttachPTY(ctx context.Context, sandboxID, sessionKey string, opts backend.PTYOpts, stdin io.Reader, stdout io.Writer) error {
	cmd := opts.Cmd
	if len(cmd) == 0 {
		cmd = []string{"/bin/sh", "-l"}
	}
	workdir := opts.WorkDir
	if workdir == "" {
		workdir = "/workspace"
	}
	rows, cols := opts.Rows, opts.Cols
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}

	if slices.Contains(opts.Env, "HOME="+guestHome) {
		b.ensureGuestIdentity(ctx, sandboxID)
	}
	createResp, err := b.cli.ContainerExecCreate(ctx, containerName(sandboxID), types.ExecConfig{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
		Env:          opts.Env,
		WorkingDir:   workdir,
		Cmd:          cmd,
	})
	if err != nil {
		return fmt.Errorf("pty exec create: %w", err)
	}

	if sessionKey != "" {
		b.ptyMu.Lock()
		b.ptys[sessionKey] = createResp.ID
		b.ptyMu.Unlock()
		defer func() {
			b.ptyMu.Lock()
			delete(b.ptys, sessionKey)
			b.ptyMu.Unlock()
		}()
	}

	attach, err := b.cli.ContainerExecAttach(ctx, createResp.ID, types.ExecStartCheck{Tty: true})
	if err != nil {
		return fmt.Errorf("pty exec attach: %w", err)
	}
	defer attach.Close()

	_ = b.cli.ContainerExecResize(ctx, createResp.ID, container.ResizeOptions{
		Height: uint(rows),
		Width:  uint(cols),
	})

	errCh := make(chan error, 2)
	go func() {
		_, copyErr := io.Copy(attach.Conn, stdin)
		_ = attach.CloseWrite()
		errCh <- copyErr
	}()
	go func() {
		_, copyErr := io.Copy(stdout, attach.Reader)
		errCh <- copyErr
	}()

	select {
	case <-ctx.Done():
		attach.Close()
		return ctx.Err()
	case err := <-errCh:
		attach.Close()
		if err != nil && ctx.Err() == nil && err != io.EOF {
			return err
		}
		return nil
	}
}

func (b *Backend) ResizePTY(ctx context.Context, sandboxID, sessionKey string, rows, cols uint16) error {
	_ = sandboxID
	b.ptyMu.Lock()
	execID := b.ptys[sessionKey]
	b.ptyMu.Unlock()
	if execID == "" {
		return fmt.Errorf("pty session %q not found", sessionKey)
	}
	return b.cli.ContainerExecResize(ctx, execID, container.ResizeOptions{
		Height: uint(rows),
		Width:  uint(cols),
	})
}

func (b *Backend) AttachExec(ctx context.Context, sandboxID string, opts backend.AttachExecOpts, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(opts.Cmd) == 0 {
		return fmt.Errorf("cmd is required")
	}
	workdir := opts.WorkDir
	if workdir == "" {
		workdir = "/workspace"
	}
	env := make([]string, 0, len(opts.Env))
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	if opts.Env["HOME"] == guestHome {
		b.ensureGuestIdentity(ctx, sandboxID)
	}
	createResp, err := b.cli.ContainerExecCreate(ctx, containerName(sandboxID), types.ExecConfig{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          false,
		Env:          env,
		WorkingDir:   workdir,
		Cmd:          opts.Cmd,
	})
	if err != nil {
		return mapExecErr("attach exec create", err)
	}

	attach, err := b.cli.ContainerExecAttach(ctx, createResp.ID, types.ExecStartCheck{Tty: false})
	if err != nil {
		return mapExecErr("attach exec attach", err)
	}
	defer attach.Close()

	errCh := make(chan error, 2)
	go func() {
		if stdin == nil {
			_ = attach.CloseWrite()
			errCh <- nil
			return
		}
		_, copyErr := io.Copy(attach.Conn, stdin)
		_ = attach.CloseWrite()
		errCh <- copyErr
	}()
	go func() {
		_, copyErr := stdcopy.StdCopy(stdout, stderr, attach.Reader)
		errCh <- copyErr
	}()

	select {
	case <-ctx.Done():
		attach.Close()
		return ctx.Err()
	case err := <-errCh:
		attach.Close()
		if err != nil && ctx.Err() == nil && err != io.EOF {
			return err
		}
		return nil
	}
}

var _ backend.Backend = (*Backend)(nil)

// CopyToWorkspace writes a single file into /workspace/<destRel> using Docker copy API.
func (b *Backend) CopyToWorkspace(ctx context.Context, sandboxID, destRel string, r io.Reader) error {
	destRel = strings.TrimPrefix(strings.TrimSpace(destRel), "/")
	if destRel == "" || destRel == "." {
		return fmt.Errorf("path is required")
	}
	data, err := io.ReadAll(io.LimitReader(r, 64<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 64<<20 {
		return fmt.Errorf("file too large")
	}
	base := path.Base(destRel)
	dir := path.Dir(destRel)
	if dir == "." {
		dir = ""
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name:    base,
		Mode:    0o644,
		Size:    int64(len(data)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	guestDir := "/workspace"
	if dir != "" {
		guestDir = path.Join("/workspace", dir)
		// Ensure parent directory exists inside the container.
		if _, err := b.Exec(ctx, sandboxID, backend.ExecOpts{
			Cmd:     []string{"mkdir", "-p", "--", guestDir},
			WorkDir: "/workspace",
		}); err != nil {
			return fmt.Errorf("mkdir: %w", err)
		}
	}
	return b.cli.CopyToContainer(ctx, containerName(sandboxID), guestDir, &buf, types.CopyToContainerOptions{})
}

// CopyFromWorkspace reads a single file from /workspace/<srcRel>.
func (b *Backend) CopyFromWorkspace(ctx context.Context, sandboxID, srcRel string) (io.ReadCloser, error) {
	srcRel = strings.TrimPrefix(strings.TrimSpace(srcRel), "/")
	if srcRel == "" || srcRel == "." {
		return nil, fmt.Errorf("path is required")
	}
	guest := path.Join("/workspace", srcRel)
	rc, _, err := b.cli.CopyFromContainer(ctx, containerName(sandboxID), guest)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		rc.Close()
		return nil, err
	}
	if hdr.FileInfo().IsDir() {
		rc.Close()
		return nil, fmt.Errorf("is a directory")
	}
	return &tarFileReader{r: tr, closer: rc}, nil
}

type tarFileReader struct {
	r      *tar.Reader
	closer io.Closer
}

// ListWorkspaceDir lists the immediate children of /workspace/<rel> via the
// Docker archive API, so the guest image needs no extra tooling.
// rel "" or "." lists the workspace root.
func (b *Backend) ListWorkspaceDir(ctx context.Context, sandboxID, rel string) ([]workspace.DirEntry, error) {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	guest := "/workspace"
	if rel != "" && rel != "." {
		guest = path.Join("/workspace", rel)
	}
	rc, _, err := b.cli.CopyFromContainer(ctx, containerName(sandboxID), guest)
	if err != nil {
		return nil, guestPathErr(guest, err)
	}
	defer rc.Close()
	return dirEntriesFromTar(path.Base(guest), rc)
}

// dirEntriesFromTar reads the daemon's archive stream (names rebased to the
// listed directory's basename, root entry included) for immediate children.
func dirEntriesFromTar(base string, r io.Reader) ([]workspace.DirEntry, error) {
	tr := tar.NewReader(r)
	out := []workspace.DirEntry{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := path.Clean(hdr.Name)
		if name == base || path.Dir(name) != base {
			continue
		}
		out = append(out, workspace.DirEntry{
			Name:    path.Base(name),
			IsDir:   hdr.FileInfo().IsDir(),
			Size:    hdr.Size,
			ModTime: hdr.ModTime,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// guestPathErr preserves 404 semantics for a missing path: the daemon reports
// it as a plain error string, which the API layer matches via os.IsNotExist.
func guestPathErr(guest string, err error) error {
	msg := err.Error()
	if strings.Contains(msg, "Could not find the file") || strings.Contains(msg, "no such file or directory") {
		return &fs.PathError{Op: "list", Path: guest, Err: fs.ErrNotExist}
	}
	return err
}

func (t *tarFileReader) Read(p []byte) (int, error) { return t.r.Read(p) }
func (t *tarFileReader) Close() error               { return t.closer.Close() }
