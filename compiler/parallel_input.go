package compiler

import (
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/flowruntime"
)

// WithParallelInputIsolationAction gives a parallel branch its own copies of
// mutable map and slice input containers before invoking inner. Other Go values
// retain their identity and must be immutable during parallel execution.
func WithParallelInputIsolationAction(inner action.AnyAction) action.AnyAction {
	return flowruntime.WithParallelInputIsolationAction(inner)
}
