package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
)

type outputRunKey struct{}

// WithOutputRun only accepts the store-issued ID from ACP metadata.
// A tool argument or a path in a prompt cannot select someone else's Run.
func WithOutputRun(ctx context.Context, id string) context.Context {
	if uuid.Validate(id) != nil {
		return ctx
	}
	return context.WithValue(ctx, outputRunKey{}, id)
}

func OutputDirectory(ctx context.Context) string {
	id, _ := ctx.Value(outputRunKey{}).(string)
	if id == "" {
		return ""
	}
	return "outputs/" + id
}

func registerOutputs(r *Registry, api *RoundpenHTTP) {
	r.Register(Tool{
		Name:        "GetRunOutputs",
		Description: "Verify this Run's finished files before responding. Returns owner-only downloadPath links, previewPath for self-contained index.html and inlinePath for supported images, audio and video. Offer the actual links proactively. A missing file has not been delivered.",
		Parameters:  objectSchema(map[string]any{}),
		Call: func(ctx context.Context, actor Actor, _ json.RawMessage) (string, error) {
			id, _ := ctx.Value(outputRunKey{}).(string)
			if id == "" {
				return "", errors.New("no tracked Run output directory")
			}
			return api.do(ctx, actor, http.MethodGet, "/v1/runs/"+id+"/outputs", nil)
		},
	})
}
