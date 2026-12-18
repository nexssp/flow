package compiler

import (
	"context"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/internal/parallelinput"
)

// WithParallelInputIsolationAction gives a parallel branch its own copies of
// mutable map and slice input containers before invoking inner. Other Go values
// retain their identity and must be immutable during parallel execution.
func WithParallelInputIsolationAction(inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, input any) (any, error) {
			return next(ctx, parallelinput.Clone(input))
		}
	}).Build()
}
