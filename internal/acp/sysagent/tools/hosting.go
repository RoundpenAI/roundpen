package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var projectNumber = regexp.MustCompile(`^PRJ-[0-9]+$`)
var releaseVariable = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,79}$`)

type releaseInput struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

// Keep the workspace probe separate from the owner-only control-plane read.
// Looking up a preview must never start a shell, launch a site or create a share.
func registerHosting(r *Registry, api *RoundpenHTTP, defaultKey string, binder *AgentBinder) {
	keyDesc := "Project key, e.g. PRJ-1. Use ListProjects to match repoPath if unbound."
	if defaultKey != "" {
		keyDesc = "Defaults to the current project " + defaultKey + " when omitted."
	}
	params := objectSchema(map[string]any{
		"projectKey": map[string]any{"type": "string", "description": keyDesc},
	})
	read := func(ctx context.Context, actor Actor, raw json.RawMessage) (string, error) {
		var in struct{ ProjectKey string }
		if err := json.Unmarshal(raw, &in); err != nil {
			return "", err
		}
		key := strings.ToUpper(strings.TrimSpace(in.ProjectKey))
		if key == "" {
			key = defaultKey
		}
		if !projectNumber.MatchString(key) {
			return "", errors.New("supply a projectKey from ListProjects, e.g. PRJ-1")
		}
		return api.do(ctx, actor, http.MethodGet, "/v1/projects/"+key+"/hosting", nil)
	}
	r.Register(Tool{
		Name:        "GetProjectHosting",
		Description: "Check the project's current static build, owner preview link and deploy.sh inputs. Call again after building. assetCheck checks index.html and direct scripts and styles, not runtime behavior. Resolve failures and recheck before delivery. For preview requests (预览地址) return previewPath as an exact clickable Markdown link. It works in this console without SSH, WebFetch or publishing. If absent build first and check again. Script and build presence do not prove production deployment. settingsPath opens local release settings.",
		Parameters:  params, Call: read,
	})
	if binder == nil {
		return
	}
	r.Register(Tool{
		Name:        "CheckProjectRelease",
		Description: "Check deploy.sh prerequisites in the project's actual Bash environment (部署检查). Returns tool availability and whether referenced variables are set, never their values. Does not deploy, check credentials or prove live status. Only for release work, never needed for a Roundpen preview.",
		Parameters:  params,
		Call: func(ctx context.Context, actor Actor, raw json.RawMessage) (string, error) {
			data, err := read(ctx, actor, raw)
			if err != nil {
				return "", err
			}
			var info struct {
				ProjectKey, RepoPath string
				Script               bool
				Variables            []releaseInput
				Tools                []string
			}
			if err := json.Unmarshal([]byte(data), &info); err != nil {
				return "", err
			}
			if !info.Script {
				return data, nil
			}
			rel, err := ResolveWorkspacePath(info.RepoPath)
			if err != nil || rel != info.RepoPath {
				return "", errors.New("invalid project directory")
			}
			checks, err := binder.releaseChecks(ctx, actor, GuestAbs(rel), info.Variables, append(info.Tools, "bash"))
			if err != nil {
				return "", err
			}
			res, err := json.Marshal(map[string]any{
				"projectKey": info.ProjectKey, "workdir": GuestAbs(rel), "command": "bash ./deploy.sh",
				"variables": info.Variables, "environmentSet": checks.variables, "commandsAvailable": checks.commands,
				"deploymentStatus": "unknown",
			})
			return string(res), err
		},
	})
}

type releaseChecks struct{ variables, commands map[string]bool }

func (b *AgentBinder) releaseChecks(ctx context.Context, actor Actor, dir string, vars []releaseInput, commands []string) (releaseChecks, error) {
	var out releaseChecks
	var script strings.Builder
	// Only test for nonempty values. Never source deploy.sh or interpolate its
	// defaults, print the environment, or stream a shell transcript.
	script.WriteString("test -f ./deploy.sh && test ! -L ./deploy.sh || exit 1\n")
	for _, v := range vars {
		if !releaseVariable.MatchString(v.Name) {
			return out, errors.New("invalid release variable")
		}
		fmt.Fprintf(&script, "if [ -n \"${%s:+set}\" ]; then printf 1; else printf 0; fi\n", v.Name)
	}
	for _, cmd := range commands {
		switch cmd {
		case "bash", "ssh", "rsync", "curl", "pnpm", "npm", "docker":
		default:
			return out, errors.New("invalid release command")
		}
		fmt.Fprintf(&script, "if command -v %s >/dev/null 2>&1; then printf 1; else printf 0; fi\n", cmd)
	}
	id, err := b.ensureID(ctx, actor)
	if err != nil {
		return out, err
	}
	result, err := b.execResult(withoutPreview(ctx), id, []string{"/bin/sh", "-c", b.shellCommand(script.String())}, dir, 10*time.Second)
	if err != nil || result == nil || result.ExitCode != 0 || len(result.Stdout) != len(vars)+len(commands) || strings.Trim(string(result.Stdout), "01") != "" {
		return out, errors.New("could not check release requirements in the current workspace")
	}
	out.variables = make(map[string]bool)
	out.commands = make(map[string]bool)
	for i, v := range vars {
		out.variables[v.Name] = result.Stdout[i] == '1'
	}
	for i, cmd := range commands {
		out.commands[cmd] = result.Stdout[len(vars)+i] == '1'
	}
	return out, nil
}
