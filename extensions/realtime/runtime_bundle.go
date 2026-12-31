package realtime

import (
	"maps"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	argSchemas := compiler.DeriveArgSchemas(WheelScheduleAction(), WheelCancelAction(), WheelAdvanceAction())
	maps.Copy(argSchemas, compiler.DeriveStreamArgSchemas(TickerSource()))
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{Library()},
		ArgSchemas: argSchemas,
	}
}
