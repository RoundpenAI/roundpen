package manager

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/acp/sysagent/tools"
	"github.com/RoundpenAI/roundpen/internal/authz"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/toolgw"
)

// The effective surface is the intersection of this list and the existing
// session registry. Adding a System Agent tool never exports it implicitly.
func openCodeTool(name, profile string, routine RoutineStart) bool {
	switch name {
	case "browser_navigate", "browser_snapshot":
		return routine.RunKey == "" && profile == "" || routine.RunKey != "" && routine.Autonomy == "browse"
	case "FinishRun", "RequestRoutineConfirm", "UpdateRoutineState":
		return routine.RunKey != ""
	case "Read", "Glob", "ListDirectoryGrants":
		return profile == ""
	case "browser_start", "browser_hover", "HostMove", "HostRename", "HostCopy", "HostMkdir", "ScanTVGaps", "OpenHostPath", "OnThisDay",
		"browser_click", "browser_type", "browser_press", "browser_set_viewport",
		"ListEnvironments", "ListRoutines", "GetRoutine", "CreateRoutine", "UpdateRoutine",
		"ListProjects", "GetProject", "ListProjectWorkers", "DelegateProjectWork":
		return routine.RunKey == "" && (profile == "" || profile == tools.ProfileCoordinator)
	}
	return false
}

func approveTool(ask opencode.Ask, name string, args json.RawMessage) bool {
	if ask == nil || len(args) > 4096 {
		return false
	}
	title := "OpenCode · " + name
	resp, err := ask(acp.RequestPermissionRequest{
		ToolCall: acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(uuid.NewString()), Title: &title, RawInput: args},
		Options: []acp.PermissionOption{
			{Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow", Name: "允许一次"},
			{Kind: acp.PermissionOptionKindRejectOnce, OptionId: "reject", Name: "拒绝"},
		},
	})
	return err == nil && resp.Outcome.Selected != nil && resp.Outcome.Selected.OptionId == "allow"
}

func (m *Manager) toolServer(rt *Runtime, routine RoutineStart, job *OpenCodeJob, ask opencode.Ask, ready func()) (*mcp.Server, int) {
	server := mcp.NewServer(&mcp.Implementation{Name: "roundpen", Version: "1"}, &mcp.ServerOptions{
		InitializedHandler: func(context.Context, *mcp.InitializedRequest) { ready() },
	})
	// Snapshot bound closures so a late call cannot finish another segment.
	reg := tools.NewRegistry()
	rt.mu.Lock()
	for _, t := range rt.registry.List() {
		if openCodeTool(t.Name, rt.Profile, routine) {
			switch t.Name {
			case "Read":
				t.Description = "Read text from an absolute path in a granted NAS folder. For project files use the native read tool."
			case "Glob":
				t.Description = "List files matching a pattern under an absolute, granted NAS directory. Always supply path and pattern."
			}
			reg.Register(t)
		}
	}
	rt.mu.Unlock()
	gw := toolgw.New(reg)
	var mu sync.Mutex
	closed := false
	for _, t := range reg.List() {
		server.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			mu.Lock()
			defer mu.Unlock()
			if closed || ctx.Err() != nil {
				return nil, errors.New("turn ended")
			}
			args := req.Params.Arguments
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			// Workspace reads use the confined ACP callbacks. These two
			// Roundpen tools are only for absolute, granted NAS paths.
			var nasPath string
			if t.Name == "Read" || t.Name == "Glob" {
				var a struct {
					Path string
					File string `json:"file_path"`
				}
				if json.Unmarshal(args, &a) != nil {
					return nil, errors.New("invalid arguments")
				}
				if t.Name == "Read" {
					a.Path = a.File
				}
				nasPath = a.Path
				if !path.IsAbs(a.Path) || path.Clean(a.Path) != a.Path || a.Path == "/workspace" || strings.HasPrefix(a.Path, "/workspace/") {
					return nil, errors.New("use a granted absolute NAS path")
				}
			}
			if routine.RunKey != "" {
				switch t.Name {
				case "UpdateRoutineState":
					var a struct{ Key string }
					if job == nil || json.Unmarshal(args, &a) != nil || a.Key != job.RoutineKey {
						return nil, errors.New("invalid routine key")
					}
				case "browser_navigate":
					if !allowedRoutineURL(job, args) {
						return nil, errors.New("URL outside routine hosts")
					}
				}
			}
			if routine.RunKey == "" && !approveTool(ask, t.Name, args) {
				return nil, errors.New("Roundpen did not approve this action")
			}
			ctx = authz.WithActor(ctx, rt.actor.Authz())
			p := m.sys.PolicyFor(ctx, rt.actor.Username, rt.assistantID)
			if p == nil || ctx.Err() != nil || (p.NetworkTier != policy.NetworkDevSites && p.NetworkTier != policy.NetworkAll) {
				return nil, errors.New("assistant policy unavailable or revoked")
			}
			if !p.Capabilities.Shell && t.Name == "HostCopy" {
				var input struct{ From string }
				if json.Unmarshal(args, &input) != nil || !path.IsAbs(input.From) || path.Clean(input.From) != input.From || input.From == "/workspace" || strings.HasPrefix(input.From, "/workspace/") {
					return nil, errors.New("workspace unavailable")
				}
			}
			if nasPath != "" && !policy.CheckDirectory(p, nasPath, "read").Allowed {
				return nil, errors.New("NAS directory access denied")
			}
			res := gw.Invoke(ctx, toolgw.Call{Actor: rt.actor, AssistantID: rt.assistantID, SessionID: rt.SessionID, Name: t.Name, Args: args, Policy: p})
			if routine.RunKey != "" && strings.HasPrefix(t.Name, "browser_") && !allowedRoutineURL(job, []byte(res.Content)) {
				return nil, errors.New("browser content outside routine hosts")
			}
			if res.Err == nil && (t.Name == "FinishRun" || t.Name == "RequestRoutineConfirm") {
				closed = true
			}
			return &mcp.CallToolResult{IsError: res.Err != nil, Content: []mcp.Content{&mcp.TextContent{Text: res.Content}}}, nil
		})
	}
	return server, len(reg.List())
}

func allowedRoutineURL(job *OpenCodeJob, raw []byte) bool {
	var a struct{ URL string }
	if job == nil || json.Unmarshal(raw, &a) != nil {
		return false
	}
	u, err := url.Parse(a.URL)
	return err == nil && u.User == nil && (u.Scheme == "http" || u.Scheme == "https") && slices.Contains(job.Hosts, strings.ToLower(u.Hostname()))
}
