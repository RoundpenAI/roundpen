package template

import (
	"errors"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/config"
)

// ErrUnsupportedTemplate must stay distinct from ErrNotFound. Unknown template
// names may be raw OCI images, but retired templates must never fall back to a pull.
var ErrUnsupportedTemplate = errors.New("only OCI agent templates are supported, connect Docker Browserless or a remote CDP service in Browser settings")

// ValidateAgentSlot also checks profile for persisted templates predating slot.
func ValidateAgentSlot(slot, profile string) error {
	if slot = strings.TrimSpace(slot); slot != "" && !strings.EqualFold(slot, "agent") {
		return ErrUnsupportedTemplate
	}
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "browser", "mobile":
		return ErrUnsupportedTemplate
	}
	return nil
}

// ValidateAgentRef reserves the former built-in name even on a fresh database.
func ValidateAgentRef(raw string) error {
	ref := ParseRef(raw)
	if config.IsLegacyDiskImage(raw) || (ref.Namespace == DefaultNamespace && ref.Name == "browser-desktop") {
		return ErrUnsupportedTemplate
	}
	return nil
}

func validateStoredTemplate(ns, name, slot, profile, image string) error {
	if err := ValidateAgentSlot(slot, profile); err != nil {
		return err
	}
	if err := ValidateAgentRef(DisplayName(ns, name)); err != nil {
		return err
	}
	return ValidateAgentRef(image)
}
