package docker

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"

	"github.com/RoundpenAI/roundpen/internal/backend"
)

func TestStartIdentifiesMissingContainer(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		missing bool
	}{
		{404, "No such container: roundpen-old", true},
		{404, "network not found", false},
		{500, "daemon unavailable", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/containers/roundpen-old/start") {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"message":%q}`, tc.message)
			}))
			defer server.Close()
			cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithVersion("1.45"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			b := &Backend{cli: cli}
			if err := b.Start(t.Context(), "old"); err == nil || errors.Is(err, backend.ErrContainerMissing) != tc.missing {
				t.Fatalf("wrong classification: %v", err)
			}
		})
	}
}
