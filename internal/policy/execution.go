package policy

import (
	"context"
	"fmt"
	"net/http"
)

// Loader returns a fresh policy for the authenticated owner of a live session.
// It is invoked again after an interactive permission prompt.
type Loader func(ctx context.Context, owner, sessionID string) (*Profile, error)

type executionKey struct{}

func WithProfile(ctx context.Context, p *Profile) context.Context {
	return context.WithValue(ctx, executionKey{}, p)
}

// FromContext returns nil for direct, non-assistant operations.
func FromContext(ctx context.Context) *Profile {
	p, _ := ctx.Value(executionKey{}).(*Profile)
	return p
}

// Denied is returned to the model without opening an ordinary permission prompt.
type Denied struct{ Decision }

func (d Denied) Error() string {
	return fmt.Sprintf("policy denied %s %q: %s", d.Dimension, d.Target, d.Reason)
}

// GitProxy handles short-lived Git RPCs on the restricted network.
type GitProxy func(http.ResponseWriter, *http.Request, *Profile)
