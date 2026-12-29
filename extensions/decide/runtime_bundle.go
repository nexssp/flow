package decide

import (
	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

// RuntimeBundle exposes only parser-free runtime capabilities to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{ID: ID, Libraries: []action.Library{{Name: ID, Actions: []action.AnyAction{DecideAction}}}}
}
