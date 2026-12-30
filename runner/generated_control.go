package runner

import (
	"context"
	"errors"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/flowruntime"
)

// NewGeneratedLoop builds Flow's bounded `loop(body) until(condition)` control
// node using direct Go condition evaluation. It runs at most 15 turns and
// evaluates the condition in the surrounding expression scope against each
// turn's output, matching source loop semantics.
func NewGeneratedLoop(
	until string,
	position GeneratedPosition,
	body action.AnyAction,
	condition func(map[string]any) (any, error),
) action.AnyAction {
	if body == nil {
		return action.New("loop", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated loop has no body"))
		}).Build()
	}
	if condition == nil {
		return action.New("loop", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated loop has no termination condition"))
		}).Build()
	}
	return flowruntime.NewLoop(until, body, func(runCtx context.Context, output any) (any, error) {
		environment := compiler.MergeSymbolNamespaces(runCtx, compiler.BuildEnv(output))
		environment = MergeGeneratedCLIEnvironment(runCtx, environment)
		return condition(environment)
	})
}

// NewGeneratedLet evaluates a Flow `let` binding expression in the current
// expression scope and passes the current payload through unchanged.
func NewGeneratedLet(
	position GeneratedPosition,
	name string,
	value func(map[string]any) (any, error),
) action.AnyAction {
	if value == nil {
		return action.New("let.evaluate", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated let has no value evaluator"))
		}).Build()
	}
	return flowruntime.NewLet(name, func(execCtx context.Context, input any) (any, error) {
		environment := compiler.MergeSymbolNamespaces(execCtx, compiler.BuildEnv(input))
		environment = MergeGeneratedCLIEnvironment(execCtx, environment)
		return value(environment)
	})
}

// NewGeneratedRace runs candidates concurrently through Kernel's race
// composition: the first successful result wins, siblings are canceled, and
// all launched work is joined before returning.
func NewGeneratedRace(position GeneratedPosition, candidates ...action.AnyAction) action.AnyAction {
	if len(candidates) == 0 {
		return action.New("race", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated race requires at least one candidate"))
		}).Build()
	}
	prepared := make([]action.AnyAction, len(candidates))
	for i, candidate := range candidates {
		if candidate != nil {
			candidate = compiler.WithChildExpressionScopeAction(candidate)
		}
		prepared[i] = candidate
	}
	return action.RaceAny("race", prepared...).Build()
}
