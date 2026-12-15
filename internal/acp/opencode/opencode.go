// Package opencode prepares a single-turn OpenCode ACP command.
package opencode

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/sandbox"
)

const ID = "opencode"
const GoID = "opencode-go"

// The executor records the exact Go model so retries cannot silently switch.
var GoModels = []string{"kimi-k3", "glm-5.4", "qwen4-max", "deepseek-v4.1-flash"}

func Valid(executor string) bool {
	id, ok := strings.CutPrefix(executor, GoID+"/")
	return executor == ID || (ok && slices.Contains(GoModels, id))
}

//go:embed free.sh
var freeMonitor string

var ErrFreeLimit = errors.New("OpenCode 免费额度已用尽，请稍后重试或手动切换执行方式")

//go:embed guest.sh
var guest string

// Only models reviewed for the free, no-training tier are eligible. Check
// availability and prices against the installed CLI on every invocation.
var preferred = []string{"deepseek-v4.1-flash-free", "hy4-flash-free"}

func selectModel(data []byte, executor string) string {
	if !Valid(executor) {
		return ""
	}
	provider, requested, _ := strings.Cut(executor, "/")
	available := make(map[string]bool)
	for len(data) > 0 {
		header, body, ok := bytes.Cut(data, []byte("\n"))
		if !ok {
			break
		}
		if !bytes.HasPrefix(header, []byte(provider+"/")) {
			data = body
			continue
		}
		var model struct {
			ID         string
			ProviderID string
			Status     string
			API        struct {
				ID  string
				URL string
			}
			Cost         map[string]any
			Capabilities struct{ ToolCall bool }
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		if decoder.Decode(&model) != nil {
			return ""
		}
		data = body[decoder.InputOffset():]
		name := provider + "/" + model.ID
		if string(header) != name || model.ProviderID != provider || model.Status != "active" || !model.Capabilities.ToolCall || model.API.ID != model.ID {
			continue
		}
		if provider == GoID {
			if model.ID == requested && strings.HasPrefix(model.API.URL, "https://opencode.ai/inference/go/") {
				return name
			}
			continue
		}
		available[model.ID] = strings.HasPrefix(model.API.URL, "https://opencode.ai/inference/") && !strings.HasPrefix(model.API.URL, "https://opencode.ai/inference/go/") &&
			model.Cost["input"] == float64(0) && model.Cost["output"] == float64(0) && zero(model.Cost)
	}
	if provider != ID {
		return ""
	}
	for _, id := range preferred {
		if available[id] {
			return ID + "/" + id
		}
	}
	return ""
}

func zero(value any) bool {
	switch v := value.(type) {
	case float64:
		return v == 0
	case map[string]any:
		for _, item := range v {
			if !zero(item) {
				return false
			}
		}
		return true
	}
	return false
}

func command(args ...string) []string {
	return append([]string{"/usr/bin/env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "/bin/sh", "-c", freeMonitor + "\n" + guest, "roundpen"}, args...)
}

const isolatedPrefix = "/tmp/roundpen-chat-"

// ChatDirectory is outside /workspace so all ACP workspace callbacks
// fail their normal checkout containment check.
func ChatDirectory() string { return isolatedPrefix + uuid.NewString() }

func isolated(cwd string) bool {
	suffix, ok := strings.CutPrefix(cwd, isolatedPrefix)
	id, err := uuid.Parse(suffix)
	return ok && err == nil && id.String() == suffix
}

func Prepare(ctx context.Context, sb sandbox.Manager, sandboxID, cwd, executor string, readOnly bool) (providers.Provider, string, error) {
	var empty providers.Provider
	if !Valid(executor) {
		return empty, "", errors.New("unknown OpenCode executor")
	}
	provider, _, _ := strings.Cut(executor, "/")
	if path.Clean(cwd) != cwd || (cwd != "/workspace" && !strings.HasPrefix(cwd, "/workspace/") && !isolated(cwd)) {
		return empty, "", errors.New("OpenCode 工作目录无效")
	}
	result, err := sb.Exec(ctx, sandboxID, sandbox.ExecRequest{WorkDir: "/tmp", Cmd: command("models", provider), Timeout: 10 * time.Minute})
	if err != nil || result == nil || result.ExitCode != 0 {
		if ctx.Err() != nil {
			return empty, "", ctx.Err()
		}
		return empty, "", errors.New("OpenCode 准备失败，请检查沙箱能否访问 npm 和 models.dev 后重试")
	}
	model := selectModel(result.Stdout, executor)
	if model == "" && provider == GoID {
		return empty, "", errors.New("所选 OpenCode Go 模型暂不可用，请选择其他模型")
	}
	if model == "" {
		return empty, "", errors.New("OpenCode 暂无符合要求的免费模型，本次未调用付费模型")
	}
	// Do not expose terminal, external directories, network tools or sub-agents.
	// Order matters to OpenCode: wildcard first, then the specific overrides.
	read, edit := "allow", "ask"
	if isolated(cwd) {
		read, edit = "deny", "deny"
	}
	if readOnly {
		edit = "deny"
	}
	config, _ := json.Marshal(map[string]any{
		"enabled_providers": []string{provider}, "model": model, "small_model": model,
		"mcp":   map[string]any{"timeout": map[string]int{"execution": 600000}},
		"share": "disabled", "autoupdate": false, "lsp": false, "formatter": false,
		"permission": map[string]string{"*": "deny", "read": read, "list": read, "glob": read, "grep": read, "edit": edit, "roundpen_*": "allow", "external_directory": "deny"},
	})
	repo := strings.TrimPrefix(cwd, "/workspace/")
	if isolated(cwd) {
		repo = ""
	} else if cwd == "/workspace" {
		repo = "."
	}
	cmd := command("acp", repo, cwd, string(config), provider)
	return providers.Provider{ID: provider, Name: "OpenCode", Enabled: true, Mode: "stdio", Command: cmd[0], Args: cmd[1:]}, model, nil
}
