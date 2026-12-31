package decide

import (
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{{Name: ID, Actions: []action.AnyAction{DecideAction}}},
		ArgSchemas: compiler.DeriveArgSchemas(DecideAction),
	}
}
