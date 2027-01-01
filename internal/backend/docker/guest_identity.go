package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
)

const guestHome = "/home/roundpen"

// A bind mount is owned by a numeric host UID:GID. OpenSSH calls getpwuid
// even when HOME is set. Populate the container's local files on first use,
// including containers left running across a Roundpen upgrade. Never execute
// a guest program as root or change ownership of the mounted workspace.
func (b *Backend) ensureGuestIdentity(ctx context.Context, sandboxID string) {
	cached, _ := b.guestUsers.LoadOrStore(sandboxID, &sync.Once{})
	once := cached.(*sync.Once)
	once.Do(func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := b.prepareGuestIdentity(ctx, sandboxID); err != nil {
			// Missing NSS data must not block unrelated tools. Retry on next use.
			b.guestUsers.CompareAndDelete(sandboxID, once)
			slog.Warn("sandbox user lookup setup", "sandbox", sandboxID, "err", err)
		}
	})
}

func guestIDs(info types.ContainerJSON, sandboxID string) (string, string, bool) {
	cfg := info.Config
	if info.ContainerJSONBase == nil || info.ID == "" || info.HostConfig == nil || info.HostConfig.ReadonlyRootfs ||
		cfg == nil || cfg.Labels["roundpen.sandbox_id"] != sandboxID ||
		(!slices.Contains(cfg.Env, "ROUNDPEN_SLOT=agent") && !slices.Contains(cfg.Env, "ROUNDPEN_SLOT=agent-job")) {
		return "", "", false
	}
	home := false
	for _, mount := range info.Mounts {
		switch dest := path.Clean(mount.Destination); {
		case dest == "/" || dest == "/etc" || strings.HasPrefix(dest, "/etc/"):
			return "", "", false
		case dest == guestHome && mount.RW:
			home = true
		}
	}
	user, group, ok := strings.Cut(cfg.User, ":")
	uid, uerr := strconv.ParseUint(user, 10, 32)
	gid, gerr := strconv.ParseUint(group, 10, 32)
	if !home || !ok || uerr != nil || gerr != nil || uid == 0 || uid >= 1<<32-1 || gid >= 1<<32-1 {
		return "", "", false
	}
	return strconv.FormatUint(uid, 10), strconv.FormatUint(gid, 10), true
}

func (b *Backend) prepareGuestIdentity(ctx context.Context, sandboxID string) error {
	info, err := b.cli.ContainerInspect(ctx, containerName(sandboxID))
	if err != nil {
		return err
	}
	uid, gid, ok := guestIDs(info, sandboxID)
	if !ok {
		return nil
	}

	// Pin all reads/writes to the inspected instance. Preserve image records,
	// omit supplementary groups and give the new account no password login.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range []struct{ file, id, fields string }{
		{"group", gid, ""},
		{"passwd", uid, gid + ":Roundpen:" + guestHome + ":/bin/sh"},
	} {
		data, mode, err := b.guestAccountFile(ctx, info.ID, f.file)
		if err != nil {
			return err
		}
		updated, err := appendGuestRecord(data, f.id, f.fields)
		if err != nil {
			return err
		}
		if updated == nil {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: f.file, Size: int64(len(updated)), Mode: mode, ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := tw.Write(updated); err != nil {
			return err
		}
	}
	if buf.Len() == 0 {
		return nil
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return b.cli.CopyToContainer(ctx, info.ID, "/etc", &buf, types.CopyToContainerOptions{})
}

func (b *Backend) guestAccountFile(ctx context.Context, containerID, name string) ([]byte, int64, error) {
	r, stat, err := b.cli.CopyFromContainer(ctx, containerID, "/etc/"+name)
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	tr := tar.NewReader(r)
	h, err := tr.Next()
	if err != nil {
		return nil, 0, err
	}
	if h.Name != name || h.Typeflag != tar.TypeReg || h.Uid != 0 || h.Gid != 0 || h.Mode != 0644 ||
		h.Size > 1<<20 || stat.LinkTarget != "" {
		return nil, 0, fmt.Errorf("unexpected /etc/%s metadata", name)
	}
	data, err := io.ReadAll(tr)
	return data, h.Mode, err
}

func appendGuestRecord(data []byte, id, fields string) ([]byte, error) {
	name := "roundpen-" + id
	for line := range strings.Lines(string(data)) {
		parts := strings.SplitN(line, ":", 4)
		if len(parts) >= 3 && parts[2] == id {
			return nil, nil
		}
		if parts[0] == name {
			return nil, fmt.Errorf("guest name %q already in use", name)
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return fmt.Appendf(data, "%s:!:%s:%s\n", name, id, fields), nil
}
