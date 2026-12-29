package nodes_distribute

import (
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"distribute.map": {{Name: "action", Kind: compiler.ArgCapabilityRef}},
		},
	}
}
