package realtime

import (
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	argSchemas := compiler.DeriveArgSchemas(WheelScheduleAction(), WheelCancelAction(), WheelAdvanceAction())
	// realtime.ticks is a stream source, so declare its scalar options explicitly.
	argSchemas["realtime.ticks"] = []compiler.ArgFieldSpec{
		{Name: "hz", Kind: compiler.ArgInt},
		{Name: "max_catchup_ms", Kind: compiler.ArgInt},
	}
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{Library()},
		ArgSchemas: argSchemas,
	}
}
