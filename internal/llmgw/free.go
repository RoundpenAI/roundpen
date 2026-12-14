package llmgw

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

const (
	// FreeItemID is the built-in FREE cloud provider; cannot be deleted.
	FreeItemID = "roundpen-free"

	// DefaultFreeBaseURL is the fixed Roundpen FREE cloud entry (Cloudflare Worker
	// on auth.eaxi.com). Clients append /v1/chat/completions. ROUNDPEN_FREE_LLM_BASE_URL
	// may override for ops; product builds always ship this.
	DefaultFreeBaseURL = "https://auth.eaxi.com/llm"

	// AuthModeAPIKey is the default: use the stored upstream apiKey.
	AuthModeAPIKey = "api_key"
	// AuthModeInstallIdentity mints an rp1 install token as the upstream key.
	AuthModeInstallIdentity = "install_identity"
)

// FreeEnv holds FREE LLM cloud-entry settings from the environment.
type FreeEnv struct {
	BaseURL  string
	Model    string
	TokenTTL time.Duration
}

// LoadFreeEnv returns the built-in FREE entry, with optional ROUNDPEN_FREE_LLM_* overrides.
func LoadFreeEnv() FreeEnv {
	ttl := time.Hour
	if raw := strings.TrimSpace(os.Getenv("ROUNDPEN_FREE_LLM_TOKEN_TTL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			ttl = d
		}
	}
	model := strings.TrimSpace(os.Getenv("ROUNDPEN_FREE_LLM_MODEL"))
	if model == "" {
		model = "roundpen-free"
	}
	base := strings.TrimSpace(os.Getenv("ROUNDPEN_FREE_LLM_BASE_URL"))
	if base == "" {
		base = DefaultFreeBaseURL
	}
	return FreeEnv{
		BaseURL:  base,
		Model:    model,
		TokenTTL: ttl,
	}
}

// Available is always true: FREE ships with a fixed cloud entry.
func (e FreeEnv) Available() bool {
	return true
}

// SeedFree upserts the built-in FREE provider and binds default / sysagent slots.
func SeedFree(ctx context.Context, cat *settingitems.Catalog, env FreeEnv) error {
	if cat == nil {
		return fmt.Errorf("llmgw: catalog required")
	}
	if env.BaseURL == "" {
		env.BaseURL = DefaultFreeBaseURL
	}
	if env.Model == "" {
		env.Model = "roundpen-free"
	}
	it := settingitems.Item{
		Kind:        settingitems.KindLLM,
		ID:          FreeItemID,
		Name:        "Roundpen FREE",
		Description: "Built-in free cloud entry (100 sessions per device, lifetime). Uses this install's signed identity.",
		Enabled:     true,
		Config: map[string]any{
			"protocol":     ProtocolOpenAI,
			"baseUrl":      env.BaseURL,
			"defaultModel": env.Model,
			"authMode":     AuthModeInstallIdentity,
		},
	}
	if _, err := cat.Save(ctx, it); err != nil {
		return fmt.Errorf("llmgw: seed free item: %w", err)
	}
	var defaults []settingitems.Binding
	for _, slot := range []string{settingitems.SlotLLMDefault, settingitems.SlotLLMSysAgent} {
		defaults = append(defaults, settingitems.Binding{
			Scope:  settingitems.GlobalScope,
			Slot:   slot,
			Kind:   settingitems.KindLLM,
			ItemID: FreeItemID,
			Params: map[string]any{"model": env.Model},
		})
	}
	if err := cat.SetBindings(ctx, defaults); err != nil {
		return fmt.Errorf("llmgw: bind free defaults: %w", err)
	}
	return nil
}

// NeedsFreeBootstrap reports whether default/sysagent have no LLM binding yet.
// When true, the install can enable FREE with zero admin clicks.
// Bindings that already exist (FREE or BYOK) are left alone — including the
// case where the gateway is off but slots still point at a provider.
func NeedsFreeBootstrap(snap *settingitems.Snapshot) bool {
	if snap == nil {
		return true
	}
	if _, ok := Resolve(snap, settingitems.SlotLLMDefault, ""); ok {
		return false
	}
	if _, ok := Resolve(snap, settingitems.SlotLLMSysAgent, ""); ok {
		return false
	}
	return true
}

// EnsureDefaultFree enables the gateway (when enable is non-nil) and seeds the
// built-in FREE provider when no default/sysagent binding exists. When slots are
// already bound it still refreshes the built-in FREE item's cloud base URL so
// endpoint moves (e.g. api.ttz → auth.eaxi.com/llm) apply without re-bootstrap.
// BYOK bindings are left alone.
func EnsureDefaultFree(ctx context.Context, cat *settingitems.Catalog, env FreeEnv, enable func(context.Context) error) error {
	if cat == nil {
		return fmt.Errorf("llmgw: catalog required")
	}
	if NeedsFreeBootstrap(cat.Snapshot()) {
		if enable != nil {
			if err := enable(ctx); err != nil {
				return fmt.Errorf("llmgw: enable gateway: %w", err)
			}
		}
		return SeedFree(ctx, cat, env)
	}
	return RefreshFreeCloudEntry(ctx, cat, env)
}

// RefreshFreeCloudEntry updates baseUrl/defaultModel on the built-in FREE item
// when it still uses install_identity. Missing FREE item is a no-op.
func RefreshFreeCloudEntry(ctx context.Context, cat *settingitems.Catalog, env FreeEnv) error {
	if cat == nil {
		return nil
	}
	if env.BaseURL == "" {
		env.BaseURL = DefaultFreeBaseURL
	}
	if env.Model == "" {
		env.Model = "roundpen-free"
	}
	snap := cat.Snapshot()
	it, ok := snap.Item(settingitems.KindLLM, FreeItemID)
	if !ok || it.String("authMode") != AuthModeInstallIdentity {
		return nil
	}
	if it.String("baseUrl") == env.BaseURL && it.String("defaultModel") == env.Model {
		return nil
	}
	cfg := map[string]any{}
	for k, v := range it.Config {
		cfg[k] = v
	}
	cfg["baseUrl"] = env.BaseURL
	cfg["defaultModel"] = env.Model
	cfg["authMode"] = AuthModeInstallIdentity
	_, err := cat.Save(ctx, settingitems.Item{
		Kind:        settingitems.KindLLM,
		ID:          FreeItemID,
		Name:        it.Name,
		Description: it.Description,
		Enabled:     it.Enabled,
		Config:      cfg,
	})
	if err != nil {
		return fmt.Errorf("llmgw: refresh free entry: %w", err)
	}
	return nil
}

// ModeOf reports free|byok|none from gateway enablement and slot bindings.
func ModeOf(enabled bool, snap *settingitems.Snapshot) string {
	if !enabled || snap == nil {
		return "none"
	}
	target, ok := Resolve(snap, settingitems.SlotLLMSysAgent, "")
	if !ok {
		target, ok = Resolve(snap, settingitems.SlotLLMDefault, "")
	}
	if !ok {
		return "none"
	}
	if target.ItemID == FreeItemID {
		return "free"
	}
	return "byok"
}
