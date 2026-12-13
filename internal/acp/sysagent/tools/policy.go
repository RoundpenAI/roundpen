package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/policy"
)

// BindPolicy installs a server-side loader, never model-supplied session data.
func (r *Registry) BindPolicy(sessionID string, load policy.Loader, denials *policy.DenialStore) {
	r.sessionID, r.load, r.denials = sessionID, load, denials
}

func (r *Registry) Authorize(ctx context.Context, actor Actor, name string, args json.RawMessage) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	if r.load == nil { // Standalone registries have no assistant or session.
		return ctx, nil
	}
	p, err := r.load(ctx, actor.Username, r.sessionID)
	if err != nil {
		return ctx, err
	}
	if p == nil {
		return ctx, errors.New("missing assistant policy")
	}
	d := checkTool(p, name, args)
	if !d.Allowed {
		if r.denials != nil {
			if _, err := r.denials.Record(ctx, actor.Username, p.AssistantID, r.sessionID, d); err != nil {
				return ctx, errors.Join(policy.Denied{Decision: d}, err)
			}
		}
		return ctx, policy.Denied{Decision: d}
	}
	return policy.WithProfile(ctx, p), nil
}

func checkTool(p *policy.Profile, name string, args json.RawMessage) policy.Decision {
	var in struct {
		URL      string `json:"url"`
		WorkDir  string `json:"workdir"`
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
	}
	if len(args) > 0 && json.Unmarshal(args, &in) != nil {
		return policy.Decision{Dimension: "arguments", Target: name, Reason: "invalid tool arguments"}
	}
	if strings.HasPrefix(name, "browser_") {
		if d := policy.CheckCapability(p, "browser"); !d.Allowed {
			return d
		}
		if p.NetworkTier == policy.NetworkNone {
			return policy.Decision{Dimension: "network", Target: name, Reason: "browser network disabled"}
		}
		if name == "browser_navigate" || name == "browser_explore" {
			u, err := url.Parse(strings.TrimSpace(in.URL))
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
				return policy.Decision{Dimension: "network", Target: name, Reason: "HTTP(S) URL required"}
			}
			return policy.CheckNetwork(p, in.URL)
		}
		if name == "browser_evaluate" && p.NetworkTier != policy.NetworkAll {
			return policy.Decision{Dimension: "network", Target: name, Reason: "arbitrary browser scripts require unrestricted network access"}
		}
		return policy.Decision{Allowed: true}
	}
	var location string
	mode := "read"
	switch name {
	case "Bash", "Grep", "Glob":
		if d := policy.CheckCapability(p, "shell"); !d.Allowed {
			return d
		}
		location = in.Path
		if name == "Bash" {
			location, mode = in.WorkDir, "readwrite"
		}
	case "Read", "Edit", "Write":
		location = in.FilePath
		if name != "Read" {
			mode = "readwrite"
		}
	case "ListEnvironments", "ListTemplates", "ListSessions", "GetSettings":
		return policy.Decision{Allowed: true}
	default:
		return policy.Decision{Dimension: "capability", Target: name, Reason: "unclassified tool"}
	}
	abs, err := resolveGuestAbs(location)
	if err != nil {
		return policy.Decision{Dimension: "directory", Target: location, Reason: err.Error()}
	}
	return policy.CheckDirectory(p, abs, mode)
}
