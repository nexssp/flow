package compiler

import (
	"context"

	"github.com/nexssp/kernel/action"
)

// ContextualStreamOperator binds a Flow execution context to a stream operator.
// Kernel's stream operator contract is intentionally context-free, while Flow
// expression operators need the caller's cancellation and expression budget.
type ContextualStreamOperator interface {
	WithContext(context.Context) action.StreamOperator
}

// BindStreamOperatorContext returns a context-bound operator when the operator
// supports it. Other operators are returned unchanged.
func BindStreamOperatorContext(ctx context.Context, operator action.StreamOperator) action.StreamOperator {
	contextual, ok := operator.(ContextualStreamOperator)
	if !ok {
		return operator
	}
	return contextual.WithContext(ctx)
}

// StreamOperatorBuilder adapts a context-aware builder to Kernel's
// StreamOperator contract. WithContext returns a fresh operator, so a built
// template may be reused safely by concurrent invocations.
type StreamOperatorBuilder struct {
	OperatorName string
	Bind         func(context.Context) action.StreamOperator
}

func (builder StreamOperatorBuilder) Name() string { return builder.OperatorName }

func (builder StreamOperatorBuilder) WithContext(ctx context.Context) action.StreamOperator {
	return builder.Bind(ctx)
}

func (builder StreamOperatorBuilder) Apply(upstream action.AnyStream) (action.AnyStream, error) {
	return builder.WithContext(context.Background()).Apply(upstream)
}
