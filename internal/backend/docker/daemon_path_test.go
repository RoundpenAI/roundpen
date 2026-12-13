package docker

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/docker/docker/client"
)

type volumeResponse string

func (body volumeResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	status := 200
	if !strings.HasSuffix(r.URL.Path, "/volumes/project_roundpen-data") || body == "" {
		status = 404
	}
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(body))),
	}, nil
}

func TestDaemonPath(t *testing.T) {
	t.Setenv("ROUNDPEN_DATA_ROOT", "/data")
	t.Setenv("ROUNDPEN_DOCKER_DATA_VOLUME", "project_roundpen-data")
	const existing volumeResponse = `{"Driver":"local","Mountpoint":"/engine/volumes/project_roundpen-data/_data"}`
	for _, tt := range []struct {
		name         string
		volume       volumeResponse
		source, want string
	}{
		{"workspace", existing, "/data/sandboxes/user-1/workspace", "/engine/volumes/project_roundpen-data/_data/sandboxes/user-1/workspace"},
		{"root", existing, "/data", ""},
		{"sibling", existing, "/data-other", ""},
		{"outside", existing, "/data/../outside", ""},
		{"empty mountpoint", `{"Driver":"local"}`, "/data/test", ""},
		{"volume missing", "", "/data/test", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://docker.invalid:2375"), client.WithHTTPClient(&http.Client{Transport: tt.volume}))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			got, err := (&Backend{cli: cli}).daemonPath(context.Background(), tt.source)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Fatalf("got path %q, err %v, expected %q", got, err, tt.want)
			}
		})
	}
	t.Setenv("ROUNDPEN_DOCKER_DATA_VOLUME", "")
	if got, err := (&Backend{}).daemonPath(context.Background(), "/remote/path"); err != nil || got != "/remote/path" {
		t.Fatalf("native or SSH bind path changed: %q, %v", got, err)
	}
}

func TestGatewayHosts(t *testing.T) {
	if got := gatewayHosts("http://host.docker.internal:18971"); len(got) != 1 || got[0] != "host.docker.internal:host-gateway" {
		t.Fatalf("missing host mapping: %v", got)
	}
	for _, raw := range []string{"", "http://gateway.example/host.docker.internal", "https://host.docker.internal.example"} {
		if got := gatewayHosts(raw); len(got) != 0 {
			t.Fatalf("%q unexpectedly mapped to %v", raw, got)
		}
	}
}
