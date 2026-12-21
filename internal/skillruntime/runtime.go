// Package skillruntime is the local trust boundary for skill extensions.
// Hub content is data. It cannot supply a secret destination or executable code.
package skillruntime

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"github.com/RoundpenAI/roundpen/internal/imconnect"
	"github.com/RoundpenAI/roundpen/internal/secretbox"
	"github.com/RoundpenAI/roundpen/internal/webpush"
)

type Services struct {
	DB   *sql.DB
	Box  *secretbox.Box
	Push webpush.Notifier
	IM   *imconnect.Supervisor
}
type Host struct {
	Services
	SKU   string
	Mux   *http.ServeMux
	Owned func(context.Context) bool
}
type Module struct {
	SKU   string
	Setup func(Host) Extension
}
type Extension struct {
	Panel       string        `json:"panel,omitempty"`
	Features    []string      `json:"features,omitempty"`
	Credentials []*Credential `json:"credentials,omitempty"`
	Jobs        []Job         `json:"-"`
}
type Job struct {
	Name  string
	Every time.Duration
	Check func(context.Context, time.Time) error
}
type Registry map[string]Extension

func Start(ctx context.Context, mux *http.ServeMux, services Services, owned func(context.Context, string) bool, modules ...Module) Registry {
	reg := Registry{}
	for _, module := range modules {
		sku := module.SKU
		if _, exists := reg[sku]; exists {
			panic("duplicate skill module " + sku)
		}
		host := Host{services, sku, mux, func(ctx context.Context) bool { return owned(ctx, sku) }}
		ext := module.Setup(host)
		for _, c := range ext.Credentials {
			path := "/v1/me/skill-store/" + sku + "/credentials/" + c.ID
			for _, method := range []string{"GET", "PUT", "DELETE"} {
				mux.Handle(method+" "+path, c)
			}
		}
		reg[sku] = ext
		for _, job := range ext.Jobs {
			go host.run(ctx, job)
		}
	}
	return reg
}

// A job runs serially, checks current entitlement on every wake and stops with
// the host. Individual rules, consent and durable cursors belong to the pack.
func (h Host) run(ctx context.Context, j Job) {
	t := time.NewTicker(j.Every)
	defer t.Stop()
	for ctx.Err() == nil {
		if h.Owned(ctx) {
			if err := j.Check(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Warn("skill job failed", "sku", h.SKU, "job", j.Name)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
