package runner

import (
	"context"
	"errors"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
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
	prepared := make([]GeneratedMatchCase, len(cases))
	for i, current := range cases {
		if current.Body != nil {
			current.Body = compiler.WithChildExpressionScopeAction(current.Body)
		}
		prepared[i] = current
	}
	return action.New("match.evaluate", func(execCtx context.Context, input any) (any, error) {
		environment := compiler.MergeSymbolNamespaces(execCtx, compiler.BuildEnv(input))
		environment = MergeGeneratedCLIEnvironment(execCtx, environment)
		if subject != nil {
			subjectValue, err := subject(environment)
			if err != nil {
				return nil, newGeneratedActionError(position, xerr.BadRequest("match: failed to evaluate subject", err))
			}
			environment["__match_subject__"] = subjectValue
		}
		for _, current := range prepared {
			if current.IsDefault {
				if current.Body == nil {
					return nil, newGeneratedActionError(position, errors.New("generated match default arm has no body"))
				}
				return action.InvokeAny(execCtx, current.Body, input)
			}
			if current.Condition == nil {
				continue
			}
			value, err := current.Condition(environment)
			if err != nil {
				continue
			}
			matched, ok := value.(bool)
			if !ok || !matched {
				continue
			}
			if current.Body == nil {
				return nil, newGeneratedActionError(position, errors.New("generated match arm has no body"))
			}
			return action.InvokeAny(execCtx, current.Body, input)
		}
		return input, nil
	}).Tag("control", "match").Build()
}
