// Package devenv embeds the trusted guest-side toolchain manager. No project
// files are interpreted on the host or passed to a shell.
package devenv

import (
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

//go:embed launch.sh
var launch string

//go:embed tools.py
var program string

//go:embed shim.sh
var shim string

type Request struct {
	Repository string   `json:"repository"`
	Template   string   `json:"template,omitempty"`
	Projects   []string `json:"projects,omitempty"`
	Bootstrap  bool     `json:"bootstrap,omitempty"`
	Revision   string   `json:"revision,omitempty"`
}

type Tool struct {
	ID       string `json:"id"`
	Required string `json:"required"`
	Source   string `json:"source"`
	Status   string `json:"status"`
	Version  string `json:"version,omitempty"`
	Error    string `json:"error,omitempty"`
}

type Project struct {
	Path         string   `json:"path"`
	Tools        []Tool   `json:"tools"`
	Dependencies []string `json:"dependencies,omitempty"`
}

type Report struct {
	Revision   string    `json:"revision"`
	Projects   []Project `json:"projects"`
	FreeMB     int64     `json:"freeMB"`
	Mirror     string    `json:"mirror"`
	Offline    bool      `json:"offline"`
	Bootstrap  bool      `json:"bootstrap,omitempty"`
	Partial    bool      `json:"partial,omitempty"`
	Persistent bool      `json:"persistent"`
	Error      string    `json:"error,omitempty"`
}

var ErrUnavailable = errors.New("development environment unavailable")

const (
	homeRoot      = "/home/roundpen/.roundpen/dev/v1"
	temporaryRoot = "/tmp/roundpen-dev-v1"
)

func Command(req Request, prepare, offline, persistent bool, mirror string) sandbox.ExecRequest {
	root := homeRoot
	if !persistent {
		root = temporaryRoot
	}
	mode := "check"
	if prepare && req.Bootstrap && !offline {
		mode = "bootstrap"
	}
	timeout := 25 * time.Second
	if prepare {
		timeout = 12 * time.Minute
	}
	payload, _ := json.Marshal(struct {
		Request
		Prepare bool   `json:"prepare"`
		Offline bool   `json:"offline"`
		Mirror  string `json:"mirror"`
		Shim    string `json:"shim,omitempty"`
	}{req, prepare && !req.Bootstrap, offline, mirror, shim})
	return sandbox.ExecRequest{
		WorkDir: "/workspace", Timeout: timeout,
		Cmd: []string{"/bin/sh", "-c", launch, "roundpen-dev", root, req.Repository, mode, mirror, program, string(payload)},
	}
}

// Only interactive and scheduled Bash tools opt in. The agent process,
// bootstrap scripts and control-plane Git commands keep their original PATH.
const ShellPrefix = `if [ -d /home/roundpen/.roundpen/dev/v1/shims ]; then
  export PATH="/home/roundpen/.roundpen/dev/v1/shims:$PATH"
elif [ -d /tmp/roundpen-dev-v1/shims ]; then
  export PATH="/tmp/roundpen-dev-v1/shims:$PATH"
fi
if [ "${HOME:-}" = /home/roundpen ]; then
  case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) export PATH="$PATH:$HOME/.local/bin" ;;
  esac
fi
`
