package opencode

import (
	"errors"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/settingitems"
)

const systemPrefix = "opencode-system/"

var ErrService = errors.New("系统 OpenCode 服务或模型已更改或停用，请重新选择")

// SystemService is the public projection of a configured provider. Never
// serialize a setting item, its endpoint or its credentials into a Run.
type SystemService struct {
	Executor  string `json:"executor"`
	Name      string `json:"name"`
	Vendor    string `json:"vendor"`
	Model     string `json:"model"`
	Effective bool   `json:"effective,omitempty"`
	ItemID    string `json:"-"`
}

// IsSystem also recognizes stale selections so users can still open the
// composer and change a saved default after an administrator removes it.
func IsSystem(executor string) bool { return strings.HasPrefix(executor, systemPrefix) }

func SystemServices(items *settingitems.Catalog, owner string) []SystemService {
	if items == nil || owner == "" {
		return nil
	}
	snap := items.Snapshot()
	target, _ := llmgw.Resolve(snap, settingitems.SlotLLMSysAgent, owner)
	var out []SystemService
	for _, it := range snap.Items(settingitems.KindLLM, false) {
		vendor := it.String("vendor")
		if vendor != llmgw.VendorOpenCode && vendor != llmgw.VendorOpenCodeGo {
			continue
		}
		preset := llmgw.LookupVendor(vendor)
		if it.Secret("apiKey") == "" || it.String("protocol") != preset.Protocol || it.String("baseUrl") != preset.BaseURL ||
			(it.String("authMode") != "" && it.String("authMode") != llmgw.AuthModeAPIKey) {
			continue
		}
		effective := it.ID == target.ItemID
		model := it.String("defaultModel")
		if effective {
			model = target.Model
		}
		if !preset.AllowsModel(model) {
			continue
		}
		// Pin billing path, item and model. A retry must never switch plans.
		out = append(out, SystemService{Executor: systemPrefix + vendor + "/" + it.ID + "/" + model,
			Name: it.Name, Vendor: vendor, Model: model, Effective: effective, ItemID: it.ID})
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
	if Valid(executor) {
		return nil
	}
	if a != nil && IsSystem(executor) {
		_, err := ResolveSystem(a.Items, owner, executor)
		return err
	}
	return errors.New("unknown Run executor")
}
