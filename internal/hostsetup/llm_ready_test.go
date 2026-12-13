package hostsetup

import (
	"testing"

	"github.com/RoundpenAI/roundpen/internal/config"
)

func TestLLMReadyRequiresSystemAgentProvider(t *testing.T) {
	upstream := &config.LLMGWUpstream{BaseURL: "https://example.test", APIKey: "test-key"}
	cfg := &config.Config{LLMGW: config.LLMGWConfig{Enabled: true, DefaultModel: "m", Anthropic: upstream}}
	if ready, _ := LLMReady(cfg); ready {
		t.Fatal("Anthropic alone cannot serve the system agent's chat completions")
	}
	cfg.LLMGW.OpenAI = upstream
	if ready, reason := LLMReady(cfg); !ready {
		t.Fatal(reason)
	}
}
