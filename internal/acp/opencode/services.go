package opencode

import (
	"errors"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

const (
	systemPrefix = "opencode-system/"
	modelPrefix  = "model-system/"
)

var ErrService = errors.New("系统服务或模型已更改或停用，请重新选择")

// SystemService is the public projection of a configured provider. Never
// serialize a setting item, its endpoint or its credentials into a Run.
type SystemService struct {
	Executor  string `json:"executor"`
	Name      string `json:"name"`
	Vendor    string `json:"vendor"`
	Model     string `json:"model"`
	Label     string `json:"label,omitempty"`
	Effective bool   `json:"effective,omitempty"`
	ItemID    string `json:"-"`
}

// IsSystem also recognizes stale selections so users can still open the
// composer and change a saved default after an administrator removes it.
func IsSystem(executor string) bool {
	return strings.HasPrefix(executor, systemPrefix) || IsModel(executor)
}

// IsModel identifies a configured assistant model, independent of the
// OpenCode client's personal account and cross-Run history preferences.
func IsModel(executor string) bool { return strings.HasPrefix(executor, modelPrefix) }

func SystemServices(items *settingitems.Catalog, owner string) []SystemService {
	if items == nil || owner == "" {
		return nil
	}
	snap := items.Snapshot()
	target, _ := llmgw.Resolve(snap, settingitems.SlotLLMSysAgent, owner)
	var out []SystemService
	for _, it := range snap.Items(settingitems.KindLLM, false) {
		vendor := it.String("vendor")
		preset := llmgw.LookupVendor(vendor)
		effective := it.ID == target.ItemID
		model := it.String("defaultModel")
		if effective {
			model = target.Model
		}
		// Use the same enabled items and order as the settings selector.
		// The in-process assistant speaks OpenAI chat completions.
		if it.String("protocol") != llmgw.ProtocolOpenAI || it.String("baseUrl") == "" {
			continue
		}
		auth := it.String("authMode")
		free := it.ID == llmgw.FreeItemID && auth == llmgw.AuthModeInstallIdentity
		if !free && (it.Secret("apiKey") == "" || (auth != "" && auth != llmgw.AuthModeAPIKey)) {
			continue
		}
		if preset.Preset() && (it.String("baseUrl") != preset.BaseURL || !preset.AllowsModel(model)) {
			continue
		}
		if vendor == "" {
			vendor = llmgw.VendorCustom
		}
		if model == "" {
			model = "default"
		}
		prefix, label := modelPrefix, model
		if vendor == llmgw.VendorOpenCode || vendor == llmgw.VendorOpenCodeGo {
			prefix = systemPrefix
		}
		for _, m := range preset.Models {
			if m.ID == model {
				label = m.Label
				break
			}
		}
		if free {
			vendor, label = "roundpen", "Roundpen FREE"
		}
		name := it.Name
		if name == "" {
			name = it.ID
		}
		// Only publish the configured model, not the vendor's entire price list.
		out = append(out, SystemService{Executor: prefix + vendor + "/" + it.ID + "/" + model,
			Name: name, Vendor: vendor, Model: model, Label: label, Effective: effective, ItemID: it.ID})
	}
	return out
}

// ResolveSystem matches a server-issued choice, never a client-supplied URL.
func ResolveSystem(items *settingitems.Catalog, owner, executor string) (SystemService, error) {
	for _, service := range SystemServices(items, owner) {
		if service.Executor == executor {
			return service, nil
		}
	}
	return SystemService{}, ErrService
}

func (a *Accounts) ValidateChat(owner, executor string) error {
	if Valid(executor) || executor == CodexID {
		return nil
	}
	if a != nil && IsSystem(executor) {
		_, err := ResolveSystem(a.Items, owner, executor)
		return err
	}
	return errors.New("unknown Run executor")
}
