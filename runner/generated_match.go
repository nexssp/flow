package runner

import (
	"context"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/flowruntime"
)

// GeneratedMatchCase is one ordered match arm. Condition is evaluated in the
// match environment; IsDefault selects the first fallback arm.
type GeneratedMatchCase struct {
	Condition func(map[string]any) (any, error)
	IsDefault bool
	Body      action.AnyAction
}

// NewGeneratedMatch evaluates ordered match arms without compiling or
// interpreting Flow source at runtime.
func NewGeneratedMatch(
	subject func(map[string]any) (any, error),
	cases []GeneratedMatchCase,
	position GeneratedPosition,
) action.AnyAction {
	prepared := make([]flowruntime.MatchCase, len(cases))
	for i, current := range cases {
		if current.Body != nil {
			current.Body = compiler.WithChildExpressionScopeAction(current.Body)
		}
		prepared[i] = flowruntime.MatchCase{Default: current.IsDefault, Action: current.Body}
		if !current.IsDefault && current.Condition != nil {
			condition := current.Condition
			prepared[i].Evaluate = func(_ context.Context, env map[string]any) (any, error) {
				return condition(env)
			}
		}
	}
	environment := func(execCtx context.Context, input any) map[string]any {
		env := compiler.MergeSymbolNamespaces(execCtx, compiler.BuildEnv(input))
		return MergeGeneratedCLIEnvironment(execCtx, env)
	}
	var subjectEval func(context.Context, any, map[string]any) (any, error)
	if subject != nil {
		subjectEval = func(_ context.Context, _ any, env map[string]any) (any, error) {
			value, err := subject(env)
			if err != nil {
				return nil, newGeneratedActionError(position, xerr.BadRequest("match: failed to evaluate subject", err))
			}
			return value, nil
		}
	}
	return flowruntime.NewMatch(environment, subjectEval, prepared)
}
