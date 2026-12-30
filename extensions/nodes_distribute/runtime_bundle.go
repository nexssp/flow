package nodes_distribute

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
			"distribute.map": {
				{Name: "action", Kind: compiler.ArgCapabilityRef},
				{Name: "concurrency", Kind: compiler.ArgInt},
				{Name: "rate_limit", Kind: compiler.ArgInt},
				{Name: "timeout_ms", Kind: compiler.ArgInt},
				{Name: "retries", Kind: compiler.ArgInt},
				{Name: "fail_fast", Kind: compiler.ArgBool},
			},
			"distribute.reduce": {
				{Name: "strategy", Kind: compiler.ArgString},
			},
		},
	}
}
