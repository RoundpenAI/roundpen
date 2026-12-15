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
	return append([]string{"/usr/bin/env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "/bin/sh", "-c", guest, "roundpen"}, args...)
}

func Prepare(ctx context.Context, sb sandbox.Manager, sandboxID, cwd, executor string) (providers.Provider, string, error) {
	var empty providers.Provider
	if !Valid(executor) {
		return empty, "", errors.New("unknown OpenCode executor")
	}
	provider, _, _ := strings.Cut(executor, "/")
	if path.Clean(cwd) != cwd || (cwd != "/workspace" && !strings.HasPrefix(cwd, "/workspace/")) {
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
	config, _ := json.Marshal(map[string]any{
		"enabled_providers": []string{provider}, "model": model, "small_model": model,
		"share": "disabled", "autoupdate": false, "lsp": false, "formatter": false,
		"permission": map[string]string{"*": "deny", "read": "allow", "list": "allow", "glob": "allow", "grep": "allow", "edit": "ask", "external_directory": "deny"},
	})
	repo := strings.TrimPrefix(cwd, "/workspace/")
	if cwd == "/workspace" {
		repo = "."
	}
	cmd := command("acp", repo, cwd, string(config), provider)
	return providers.Provider{ID: provider, Name: "OpenCode", Enabled: true, Mode: "stdio", Command: cmd[0], Args: cmd[1:]}, model, nil
}
