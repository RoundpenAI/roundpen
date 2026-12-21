// Package skillpacks is the composition root for reviewed local adapters.
// Ordinary Hub products with input fields and prompts require no registration.
package skillpacks

import (
	"github.com/RoundpenAI/roundpen/internal/skillpacks/tracker"
	"github.com/RoundpenAI/roundpen/internal/skillpacks/yatslist"
	"github.com/RoundpenAI/roundpen/internal/skillruntime"
	"github.com/RoundpenAI/roundpen/internal/stock"
)

func Builtins() []skillruntime.Module {
	return append(tracker.Modules(), stock.Module(), yatslist.Module())
}
