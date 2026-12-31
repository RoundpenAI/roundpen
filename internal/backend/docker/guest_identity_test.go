package docker

import (
	"archive/tar"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

func managedGuest() types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{ID: "instance", HostConfig: &container.HostConfig{}},
		Config: &container.Config{
			Env: []string{"ROUNDPEN_SLOT=agent"}, User: "980:974",
			Labels: map[string]string{"roundpen.sandbox_id": "test"},
		},
		Mounts: []types.MountPoint{{Destination: guestHome, RW: true}},
	}
}

func TestGuestIDs(t *testing.T) {
	for _, slot := range []string{"agent", "agent-job"} {
		info := managedGuest()
		info.Config.Env[0] = "ROUNDPEN_SLOT=" + slot
		if uid, gid, ok := guestIDs(info, "test"); !ok || uid != "980" || gid != "974" {
			t.Fatal(slot, uid, gid, ok)
		}
	}
	for name, change := range map[string]func(*types.ContainerJSON){
		"browser":   func(i *types.ContainerJSON) { i.Config.Env[0] = "ROUNDPEN_SLOT=browser" },
		"foreign":   func(i *types.ContainerJSON) { i.Config.Labels = nil },
		"ephemeral": func(i *types.ContainerJSON) { i.Mounts = nil },
		"readonly":  func(i *types.ContainerJSON) { i.HostConfig.ReadonlyRootfs = true },
		"mounted passwd": func(i *types.ContainerJSON) {
			i.Mounts = append(i.Mounts, types.MountPoint{Destination: "/etc/passwd"})
		},
		"mounted etc": func(i *types.ContainerJSON) { i.Mounts = append(i.Mounts, types.MountPoint{Destination: "/etc/"}) },
		"root":        func(i *types.ContainerJSON) { i.Config.User = "0:0" },
		"named":       func(i *types.ContainerJSON) { i.Config.User = "alice" },
		"malformed":   func(i *types.ContainerJSON) { i.Config.User = "980:974\nextra" },
	} {
		info := managedGuest()
		change(&info)
		if _, _, ok := guestIDs(info, "test"); ok {
			t.Fatalf("unexpected identity change for %s", name)
		}
	}
}

func TestGuestAccountRecords(t *testing.T) {
	orig := "root:x:0:0:root:/root:/bin/sh"
	got, err := appendGuestRecord([]byte(orig), "980", "974:Roundpen:/home/roundpen:/bin/sh")
	if err != nil || string(got) != orig+"\nroundpen-980:!:980:974:Roundpen:/home/roundpen:/bin/sh\n" {
		t.Fatal(string(got), err)
	}
	if again, err := appendGuestRecord(got, "980", ""); err != nil || again != nil {
		t.Fatal("duplicated user", err)
	}
	if _, err := appendGuestRecord([]byte("roundpen-980:x:77:77:guest:/home/guest:/bin/sh\n"), "980", ""); err == nil {
		t.Fatal("name collision")
	}
}

func TestGuestIdentityFirstExec(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing UID", true: "symlink"}[unsafe], func(t *testing.T) {
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/containers/roundpen-test/json") {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(managedGuest())
					return
				}
				if !strings.HasSuffix(r.URL.Path, "/containers/instance/archive") {
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(400)
					return
				}
				target := r.URL.Query().Get("path")
				if r.Method == "GET" {
					name := strings.TrimPrefix(target, "/etc/")
					contents := map[string]string{"passwd": "root:x:0:0:root:/root:/bin/sh\n", "group": "existing:x:974:\n"}[name]
					w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString([]byte("{}")))
					tw := tar.NewWriter(w)
					h := &tar.Header{Name: name, Mode: 0644, Size: int64(len(contents))}
					if unsafe && name == "passwd" {
						h.Typeflag, h.Size, h.Linkname = tar.TypeSymlink, 0, "/workspace/file"
						contents = ""
					}
					_ = tw.WriteHeader(h)
					_, _ = tw.Write([]byte(contents))
					_ = tw.Close()
					return
				}
				writes.Add(1)
				if target != "/etc" || r.Method != "PUT" || unsafe {
					t.Errorf("unexpected archive write %s", target)
				}
				tr := tar.NewReader(r.Body)
				h, err := tr.Next()
				body, _ := io.ReadAll(tr)
				if err != nil || h.Name != "passwd" || h.Mode != 0644 || h.Uid != 0 || h.Gid != 0 ||
					string(body) != "root:x:0:0:root:/root:/bin/sh\nroundpen-980:!:980:974:Roundpen:/home/roundpen:/bin/sh\n" {
					t.Errorf("unexpected archive %v %q %v", h, body, err)
				}
				if _, err := tr.Next(); err != io.EOF {
					t.Error("group already exists, must not rewrite")
				}
			}))
			defer server.Close()
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithVersion("1.45"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			b := &Backend{cli: cli}
			if unsafe {
				if err := b.prepareGuestIdentity(t.Context(), "test"); err == nil || writes.Load() != 0 {
					t.Fatal("unsafe archive accepted")
				}
				return
			}
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() { b.ensureGuestIdentity(t.Context(), "test") })
			}
			wg.Wait()
			if writes.Load() != 1 {
				t.Fatalf("writes = %d", writes.Load())
			}
		})
	}
}
