package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

func TestRunOpenCodeServices(t *testing.T) {
	reg, err := settingitems.NewRegistry([]settingitems.KindDef{llmgw.Kind()}, llmgw.Slots())
	if err != nil {
		t.Fatal(err)
	}
	cat := settingitems.NewCatalog(settingitems.NewMemoryStore(nil), reg)
	ctx := t.Context()
	if err := cat.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	save := func(id, vendor string, enabled bool) {
		t.Helper()
		_, err := cat.Save(ctx, settingitems.Item{Kind: settingitems.KindLLM, ID: id, Name: id, Enabled: enabled,
			Config: map[string]any{"vendor": vendor, "apiKey": "fixture-upstream"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	save("other", "deepseek", true)
	save("console", "opencode", true)
	save("office", "opencode-go", true)
	save("off", "opencode-go", false)
	if err := cat.SetBindings(ctx, []settingitems.Binding{{
		Scope: settingitems.UserScope("me"), Slot: settingitems.SlotLLMSysAgent, ItemID: "office",
		Params: map[string]any{"model": "glm-5.4"},
	}}); err != nil {
		t.Fatal(err)
	}
	services := opencode.SystemServices(cat, "me")
	if len(services) != 2 {
		t.Fatal(services)
	}
	body, _ := json.Marshal(services)
	for _, private := range []string{"fixture-upstream", "apiKey", "https://", "baseUrl"} {
		if strings.Contains(string(body), private) {
			t.Fatal("private provider config returned")
		}
	}
	const executor = "opencode-system/opencode-go/office/glm-5.4"
	resolve := openCodeLLMFor(cat, "http://localhost/", "internal")
	cfg, err := resolve("me", executor)
	if err != nil || cfg.BaseURL != "http://localhost/llmgw/office" || cfg.Model != "glm-5.4" || cfg.APIKey != "internal" {
		t.Fatal("unexpected gateway route", err)
	}
	if _, err := resolve("someone-else", executor); !errors.Is(err, opencode.ErrService) {
		t.Fatal("accepted another user's model override")
	}
	for _, value := range []string{
		"opencode-system/opencode-go/off/kimi-k3", "opencode-system/opencode-go/other/kimi-k3",
		"opencode-system/opencode/office/glm-5.4", "opencode-system/opencode-go/office/unknown",
		"opencode-go/glm-5.4", "opencode",
	} {
		if _, err := resolve("me", value); !errors.Is(err, opencode.ErrService) {
			t.Fatalf("accepted %s", value)
		}
	}
	save("office", "opencode-go", false)
	if _, err := resolve("me", executor); !errors.Is(err, opencode.ErrService) {
		t.Fatal("disabled service still selected")
	}
}
