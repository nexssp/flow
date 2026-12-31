package realtime

import (
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"realtime.wheel.schedule": {
				{Name: "delay_ms", Kind: compiler.ArgInt},
			},
			"realtime.wheel.cancel": {
				{Name: "timer_id", Kind: compiler.ArgInt},
			},
			"realtime.wheel.advance": {
				{Name: "dt_ms", Kind: compiler.ArgInt},
			},
		},
	}
}
