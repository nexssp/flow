package nodes_dispatch

import (
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{Dispatch}}},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"dispatch.run": {{Name: "members", Kind: compiler.ArgCapabilityRefList}},
		},
	}
}
