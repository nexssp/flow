package nodes_sequence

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
			"sequence.range": {
				{Name: "start", Kind: compiler.ArgInt},
				{Name: "count", Kind: compiler.ArgInt},
			},
		},
	}
}
