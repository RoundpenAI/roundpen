package hostsetup

import (
	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

// LLMStatus is the cold-start readiness payload for GET /v1/setup/llm-ready
// and POST /v1/setup/llm-free.
type LLMStatus struct {
	Ready         bool   `json:"ready"`
	Mode          string `json:"mode"` // free | byok | none
	Reason        string `json:"reason,omitempty"`
	FreeAvailable bool   `json:"freeAvailable"`
}

// LLMReady reports whether the control-plane LLM gateway can be used for planning/chat.
func LLMReady(cfg *config.Config, snap *settingitems.Snapshot) LLMStatus {
	free := llmgw.LoadFreeEnv()
	st := LLMStatus{FreeAvailable: free.Available(), Mode: "none"}
	if cfg == nil || !cfg.LLMGW.Enabled {
		st.Reason = "模型网关未启用。可启用 Roundpen 免费体验，或到「系统管理 → 模型服务」添加自己的 API Key。"
		return st
	}
	mode := llmgw.ModeOf(true, snap)
	st.Mode = mode
	switch mode {
	case "free", "byok":
		st.Ready = true
		return st
	default:
		st.Reason = "尚未配置上游模型。可启用 Roundpen 免费体验，或到「系统管理 → 模型服务」添加提供商。"
		return st
	}
}
