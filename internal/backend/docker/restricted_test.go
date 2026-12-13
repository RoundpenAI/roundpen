package docker

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

type commandTransport func(*http.Request) (*http.Response, error)

func (f commandTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Inspect the actual Docker SDK requests without a Docker daemon. In particular
// a denied command must never fall back to exec in the interactive container.
func TestIsolatedCommands(t *testing.T) {
	t.Setenv("ROUNDPEN_DOCKER_DATA_VOLUME", "")
	t.Setenv("ROUNDPEN_DATA_ROOT", "/tmp")
	for _, tier := range []string{policy.NetworkNone, policy.NetworkDevSites, policy.NetworkAll, "unknown"} {
		t.Run(tier, func(t *testing.T) {
			var removed, created bool
			var sock string
			transport := commandTransport(func(r *http.Request) (*http.Response, error) {
				body := ""
				code := 200
				switch {
				case strings.HasSuffix(r.URL.Path, "/containers/roundpen-account/json"):
					body = `{"Id":"parent","Image":"sha256:exact","Config":{"Env":["SECRET=no"]},"HostConfig":{"Memory":12345,"NanoCpus":145,"Mounts":[{"Type":"bind","Source":"/safe","Target":"/workspace"},{"Type":"bind","Source":"/sensitive","Target":"/host"}]}}`
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					var cfg struct {
						container.Config
						HostConfig container.HostConfig
					}
					if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
						t.Fatal(err)
					}
					h := cfg.HostConfig
					if cfg.Image != "sha256:exact" || h.Memory != 12345 || h.NanoCPUs != 145 || !h.AutoRemove || len(h.Mounts) < 1 || h.Mounts[0].Source != "/safe" || strings.Contains(strings.Join(cfg.Env, " "), "SECRET") || len(h.CapDrop) == 0 || len(h.SecurityOpt) == 0 {
						t.Fatalf("unexpected command config %+v", cfg)
					}
					wantNetwork := "none"
					if tier == policy.NetworkAll {
						wantNetwork = "default"
					}
					if string(h.NetworkMode) != wantNetwork {
						t.Fatalf("network mode %q", h.NetworkMode)
					}
					if tier == policy.NetworkDevSites {
						if len(h.Mounts) != 2 || !h.Mounts[1].ReadOnly || !strings.Contains(strings.Join(cfg.Env, " "), "http_proxy="+proxyURL) {
							t.Fatalf("missing relay: %+v", cfg)
						}
						sock = h.Mounts[1].Source
						if fi, err := os.Stat(sock); err != nil || fi.Mode()&os.ModeSocket == 0 {
							t.Fatalf("relay socket: %v", err)
						}
					} else if len(h.Mounts) != 1 || len(cfg.Env) != 0 {
						t.Fatal("unexpected mounts or env")
					}
					created = true
					code = 201
					body = `{"Id":"isolated"}`
				case strings.HasSuffix(r.URL.Path, "/containers/isolated/start"):
					code = 204
				case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/isolated"):
					code = 204
					removed = true
				default:
					t.Fatalf("unexpected docker request %s %s", r.Method, r.URL.Path)
				}
				return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://docker.invalid:2375"), client.WithHTTPClient(&http.Client{Transport: transport}))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			b := &Backend{cli: cli}
			id, cleanup, err := b.restrictedTarget(t.Context(), "roundpen-account", &policy.Profile{NetworkTier: tier})
			if tier == "unknown" {
				if err == nil || created {
					t.Fatal("unknown tier accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cleanup()
			if !created || !removed || id != "isolated" {
				t.Fatal("missing lifecycle operation")
			}
			if sock != "" {
				if _, err := os.Stat(sock); !os.IsNotExist(err) {
					t.Fatal("leaked proxy socket")
				}
			}
		})
	}
}

func TestCommandProxy(t *testing.T) {
	t.Setenv("ROUNDPEN_DOCKER_DATA_VOLUME", "")
	dir, err := os.MkdirTemp("/tmp", "rp-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Chdir(dir)
	t.Setenv("ROUNDPEN_DATA_ROOT", ".")
	p := &policy.Profile{NetworkTier: policy.NetworkDevSites, NetworkAllowlist: []string{"127.0.0.1"}}
	p.GitProxy = func(w http.ResponseWriter, r *http.Request, got *policy.Profile) {
		if got != p || r.URL.Path != "/_git/lease/info/refs" {
			t.Error("unexpected Git request")
		}
		w.WriteHeader(204)
	}
	b := &Backend{}
	path, stop, err := b.openProxy(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if !filepath.IsAbs(path) {
		t.Fatal("relative Docker bind source")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = io.WriteString(conn, "GET http://roundpen-git.invalid/_git/lease/info/refs HTTP/1.1\r\nHost: roundpen-git.invalid\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil || !strings.HasPrefix(string(raw), "HTTP/1.1 204 ") {
		t.Fatalf("proxy response %q err=%v", raw, err)
	}
	for _, test := range []struct {
		method, target string
		status         int
	}{
		{"CONNECT", "github.com.attacker.invalid:443", 403},
		{"CONNECT", "github.com:22", 403},
		{"CONNECT", "127.0.0.1:443", 502},
		{"GET", "http://github.com/", 403},
		{"GET", "http://roundpen-git.invalid/not-git", 403},
	} {
		w := httptest.NewRecorder()
		egressHandler{p}.ServeHTTP(w, httptest.NewRequest(test.method, test.target, nil))
		if w.Code != test.status {
			t.Errorf("%s: got %d", test.target, w.Code)
		}
	}
}
