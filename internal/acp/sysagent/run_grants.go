package sysagent

import (
	"context"
	"sync"
)

type grantKey struct{}

// toolGrants belongs to one Run on one live assistant. Explicit per-tool
// rejections take priority over a general allow. Never replay history as grants.
type toolGrants struct {
	mu       sync.Mutex
	all      bool
	byTool   map[string]bool
	commands map[string]bool
}

// Called under Agent.mu. Untracked prompts have no reusable identity.
func (s *session) grantsFor(runID string) *toolGrants {
	if runID == "" {
		return &toolGrants{}
	}
	if s.runGrants[runID] == nil {
		s.runGrants[runID] = &toolGrants{}
	}
	return s.runGrants[runID]
}

func promptGrants(ctx context.Context) *toolGrants {
	g, _ := ctx.Value(grantKey{}).(*toolGrants)
	return g
}

func (g *toolGrants) lookup(name string, args []byte) (allow, found bool) {
	if g == nil {
		return false, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if allow, ok := g.byTool[name]; ok {
		return allow, true
	}
	if name == "Bash" && g.commands[string(args)] {
		return true, true
	}
	return g.all, g.all
}

func (g *toolGrants) allowRepeat(args []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.commands == nil {
		g.commands = make(map[string]bool)
	}
	g.commands[string(args)] = true
}

func (g *toolGrants) apply(name, option string) bool {
	if g == nil {
		return option == "allow" || option == "allow_tool" || option == "allow_all"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch option {
	case "allow_all":
		g.all = true
		return true
	case "allow_tool", "reject_tool":
		if g.byTool == nil {
			g.byTool = make(map[string]bool)
		}
		g.byTool[name] = option == "allow_tool"
		return g.byTool[name]
	default:
		return option == "allow"
	}
}
