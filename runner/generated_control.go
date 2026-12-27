package runner

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/nodes_distribute"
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
	return action.New("loop", func(runCtx context.Context, input any) (any, error) {
		if body == nil {
			return nil, newGeneratedActionError(position, errors.New("generated loop has no body"))
		}
		if condition == nil {
			return nil, newGeneratedActionError(position, errors.New("generated loop has no termination condition"))
		}
		if !compiler.HasExpressionScope(runCtx) {
			runCtx = compiler.WithExpressionScope(runCtx, input)
		}
		current := input
		for turn := 1; turn <= 15; turn++ {
			if err := runCtx.Err(); err != nil {
				return nil, err
			}
			iterationCtx := compiler.WithChildExpressionScope(runCtx)
			output, runErr := action.InvokeAny(iterationCtx, body, current)
			if runErr != nil {
				return nil, runErr
			}
			environment := compiler.MergeSymbolNamespaces(runCtx, compiler.BuildEnv(output))
			value, evalErr := condition(environment)
			if evalErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q failed on turn %d", until, turn), evalErr)
			}
			satisfied, ok := value.(bool)
			if !ok {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q returned %T, want bool on turn %d", until, value, turn))
			}
			if satisfied {
				return output, nil
			}
			current = output
		}
		return nil, xerr.Timeout("loop [loop]: exceeded 15 turns")
	}).Tag("loop", "dynamic").Build()
}

// NewGeneratedEach builds Flow's `each` fan-out. Items run through body with
// isolated child expression scopes, results preserve input order, and
// concurrency bounds the number of in-flight items.
func NewGeneratedEach(position GeneratedPosition, concurrency int, body action.AnyAction) action.AnyAction {
	if body == nil {
		return action.New("each.map", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated each has no body"))
		}).Tag("control", "each", "fanout").Build()
	}
	itemAction := action.New("each.item", func(itemCtx context.Context, item any) (any, error) {
		return action.InvokeAny(compiler.WithChildExpressionScope(itemCtx), body, item)
	}).Tag("control", "each_item").Build()

	return action.New("each.map", func(runCtx context.Context, input any) (any, error) {
		items, err := generatedEachItems(input)
		if err != nil {
			return nil, err
		}
		if !compiler.HasExpressionScope(runCtx) {
			runCtx = compiler.WithExpressionScope(runCtx, input)
		}
		return nodes_distribute.MapAction(runCtx, itemAction, items, concurrency)
	}).Description("Map a Flow block over list items with bounded concurrency and ordered results").
		Tag("control", "each", "fanout").
		Build()
}

func generatedEachItems(input any) ([]any, error) {
	if items, ok := input.([]any); ok {
		if items == nil {
			return []any{}, nil
		}
		return items, nil
	}
	if input == nil {
		return nil, xerr.Validation("each: input must be a list, got nil")
	}
	value := reflect.ValueOf(input)
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil, xerr.Validation("each: input must be a list, got nil pointer")
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Slice && value.Kind() != reflect.Array {
		return nil, xerr.Validation("each: input must be a list, got " + reflect.TypeOf(input).String())
	}
	if err := nodes_distribute.ValidateFanoutItemCount(value.Len()); err != nil {
		return nil, err
	}
	items := make([]any, value.Len())
	for i := range items {
		items[i] = value.Index(i).Interface()
	}
	return items, nil
}

// NewGeneratedLet evaluates a Flow `let` binding expression in the current
// expression scope and passes the current payload through unchanged.
func NewGeneratedLet(
	position GeneratedPosition,
	name string,
	value func(map[string]any) (any, error),
) action.AnyAction {
	return action.New("let.evaluate", func(execCtx context.Context, input any) (any, error) {
		if value == nil {
			return nil, newGeneratedActionError(position, errors.New("generated let has no value evaluator"))
		}
		if !compiler.HasExpressionScope(execCtx) {
			execCtx = compiler.WithExpressionScope(execCtx, input)
		}
		environment := compiler.MergeSymbolNamespaces(execCtx, compiler.BuildEnv(input))
		resolved, evalErr := value(environment)
		if evalErr != nil {
			return nil, xerr.Validation(fmt.Sprintf("let: cannot evaluate binding %q", name), evalErr)
		}
		if bindErr := compiler.BindExpressionValue(execCtx, name, resolved); bindErr != nil {
			return nil, xerr.Validation("let: " + bindErr.Error())
		}
		return input, nil
	}).Tag("control", "let").Build()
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
