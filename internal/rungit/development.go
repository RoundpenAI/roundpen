package rungit

import (
	"context"
	"encoding/json"
	"path"
	"time"

	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/devenv"
	"github.com/RoundpenAI/roundpen/internal/policy"
)

// Development runs on the same owner-bound slot as discovery and snapshots.
// No host filesystem access, arbitrary installer, URL or version from the client.
func (s *Service) Development(ctx context.Context, owner, session string, req devenv.Request, prepare bool) (*devenv.Report, error) {
	if !ValidRepository(req.Repository) || session == "" || len(req.Projects) > 24 ||
		(prepare && !req.Bootstrap && (len(req.Projects) == 0 || len(req.Revision) != 64)) {
		return nil, ErrInvalid
	}
	switch req.Template {
	case "", "go", "node", "python", "rust":
	default:
		return nil, ErrInvalid
	}
	for _, folder := range req.Projects {
		if !ValidRepository(folder) {
			return nil, ErrInvalid
		}
	}
	if s == nil || s.Policy == nil || s.Exec == nil || s.Slots == nil || owner == "" {
		return nil, ErrAccess
	}
	ctx = authz.WithActor(ctx, authz.Actor{Username: owner})
	p, err := s.Policy(ctx, owner, session)
	if err != nil || p == nil || !p.Capabilities.Shell || !policy.CheckDirectory(p, path.Join("/workspace", req.Repository), "readwrite").Allowed {
		return nil, ErrAccess
	}
	profile := *p
	profile.GitProxy = nil
	online := profile.NetworkTier == policy.NetworkDevSites || profile.NetworkTier == policy.NetworkAll
	mirror := s.DevMirror
	if mirror != "cn" && mirror != "offline" {
		mirror = "official"
	}
	offline := !online || mirror == "offline"
	if !prepare || offline {
		profile.NetworkTier = policy.NetworkNone
	}
	timeout := 55 * time.Second
	if prepare {
		timeout = 13 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sb, err := s.Slots.EnsureAgent(ctx, owner)
	if err != nil || sb == nil {
		return nil, devenv.ErrUnavailable
	}
	persistent := sb.Metadata["homeHost"] != ""
	cmd := devenv.Command(req, prepare, offline, persistent, mirror)
	res, err := s.Exec.Exec(policy.WithProfile(ctx, &profile), sb.ID, cmd)
	if err != nil || res == nil || res.ExitCode != 0 || len(res.Stdout) > 256<<10 {
		return nil, devenv.ErrUnavailable
	}
	var report devenv.Report
	if json.Unmarshal(res.Stdout, &report) != nil || (report.Error == "" && !report.Bootstrap && len(report.Revision) != 64) {
		return nil, devenv.ErrUnavailable
	}
	report.Persistent = persistent
	report.Mirror = mirror
	report.Offline = offline
	return &report, nil
}
