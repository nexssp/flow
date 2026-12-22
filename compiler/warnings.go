package compiler

import (
	"context"

	"github.com/nexssp/kernel/xctx"
)

// CompileWarning is a non-fatal compile/type-analysis diagnostic. Lint adapters
// can surface it with exit code 0; strict type mode may promote the same
// condition to a compile error.
type CompileWarning struct {
	Position Position
	Kind     string
	Message  string
}

type CompileWarningObserver func(CompileWarning)

var compileWarningObserverKey = xctx.NewKey[CompileWarningObserver]("flow.compile.warning_observer")

// WithCompileWarningObserver adds a synchronous observer to ctx. Nested
// observers compose so an outer inventory does not suppress diagnostics.
func WithCompileWarningObserver(ctx context.Context, observer CompileWarningObserver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if observer == nil {
		return ctx
	}
	if previous, ok := compileWarningObserverKey.From(ctx); ok && previous != nil {
		return compileWarningObserverKey.With(ctx, func(warning CompileWarning) {
			previous(warning)
			observer(warning)
		})
	}
	return compileWarningObserverKey.With(ctx, observer)
}

func EmitCompileWarning(ctx context.Context, warning CompileWarning) {
	if ctx == nil {
		return
	}
	if observer, ok := compileWarningObserverKey.From(ctx); ok && observer != nil {
		observer(warning)
	}
}
