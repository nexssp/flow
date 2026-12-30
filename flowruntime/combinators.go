package flowruntime

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// NewBinding installs a named expression value while preserving the inner
// action's identity. Both source compilation and generated programs use it.
func NewBinding(name string, inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if !HasExpressionScope(ctx) {
				ctx = WithExpressionScope(ctx, request)
			}
			output, err := next(ctx, request)
			if err != nil {
				MarkExpressionBindingUnavailable(ctx, name)
				return nil, err
			}
			if err := BindExpressionValue(ctx, name, output); err != nil {
				return nil, xerr.Validation(err.Error())
			}
			return output, nil
		}
	}).Build()
}

// NewFallback builds the `||` fallback from two actions already prepared with
// their child expression scopes.
func NewFallback(primary, fallback action.AnyAction) action.AnyAction {
	return action.FirstSuccessAny("fallback", primary, fallback).Build()
}

// NormalizeConditionalCondition accepts named bool types as bool values.
func NormalizeConditionalCondition(inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, input any) (any, error) {
			value, err := next(ctx, input)
			if err != nil {
				return nil, err
			}
			if _, ok := value.(bool); ok {
				return value, nil
			}
			reflected := reflect.ValueOf(value)
			if reflected.IsValid() && reflected.Kind() == reflect.Bool {
				return reflected.Bool(), nil
			}
			return value, nil
		}
	}).Build()
}

// NewIf builds Flow's strict-bool if action. environment and condition preserve
// the source or generated expression-environment behavior; wrapError lets the
// generated runtime attach its source position to condition diagnostics.
func NewIf(
	condition func(context.Context, map[string]any) (any, error),
	environment func(context.Context, any) map[string]any,
	thenBranch, elseBranch action.AnyAction,
	wrapError func(error) error,
) action.AnyAction {
	if wrapError == nil {
		wrapError = func(err error) error { return err }
	}
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		value, evalErr := condition(execCtx, environment(execCtx, input))
		if evalErr != nil {
			return nil, wrapError(xerr.Validation("if: condition evaluation failed", evalErr))
		}
		matched, ok := value.(bool)
		if !ok {
			return nil, wrapError(xerr.Validation(fmt.Sprintf("if: condition must return bool, got %T", value)))
		}
		if matched {
			return action.InvokeAny(execCtx, thenBranch, input)
		}
		if elseBranch == nil {
			return input, nil
		}
		return action.InvokeAny(execCtx, elseBranch, input)
	}).Tag("control", "if").Build()
}

// NewStaticIf builds an if action whose condition is already known true/false.
func NewStaticIf(condition bool, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		if condition {
			return action.InvokeAny(execCtx, thenBranch, input)
		}
		if elseBranch == nil {
			return input, nil
		}
		return action.InvokeAny(execCtx, elseBranch, input)
	}).Tag("control", "if").Build()
}

// NewLoop builds Flow's bounded loop control node. evaluate runs against each
// turn's output; callers supply the source or generated expression evaluator.
func NewLoop(until string, body action.AnyAction, evaluate func(context.Context, any) (any, error)) action.AnyAction {
	return action.New("loop", func(runCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(runCtx) {
			runCtx = WithExpressionScope(runCtx, input)
		}
		current := input
		for turn := 1; turn <= 15; turn++ {
			if err := runCtx.Err(); err != nil {
				return nil, err
			}
			iterationCtx := WithChildExpressionScope(runCtx)
			output, runErr := action.InvokeAny(iterationCtx, body, current)
			if runErr != nil {
				return nil, runErr
			}
			value, evalErr := evaluate(runCtx, output)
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

// NewLet evaluates a Flow let binding in the current expression scope and
// passes the current payload through unchanged.
func NewLet(name string, evaluate func(context.Context, any) (any, error)) action.AnyAction {
	return action.New("let.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		value, evalErr := evaluate(execCtx, input)
		if evalErr != nil {
			return nil, xerr.Validation(fmt.Sprintf("let: cannot evaluate binding %q", name), evalErr)
		}
		if bindErr := BindExpressionValue(execCtx, name, value); bindErr != nil {
			return nil, xerr.Validation("let: " + bindErr.Error())
		}
		return input, nil
	}).Tag("control", "let").Build()
}

// NewAssert builds the shared assert(condition, message) guard. The environment
// builder and expression evaluators let source and generated modes keep their
// own compiled-expression and CLI-environment semantics.
func NewAssert(
	conditionSource,
	staticMessage,
	messageExpressionSource string,
	environment func(context.Context, any) map[string]any,
	condition func(context.Context, map[string]any) (any, error),
	message func(context.Context, map[string]any) (any, error),
) action.AnyAction {
	return action.New("assert", func(runCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(runCtx) {
			runCtx = WithExpressionScope(runCtx, input)
		}
		env := environment(runCtx, input)
		var (
			value   any
			evalErr error
		)
		if condition == nil {
			evalErr = errors.New("generated assert has no condition evaluator")
		} else {
			value, evalErr = condition(runCtx, env)
		}
		passed, ok := value.(bool)
		if evalErr == nil && ok && passed {
			return input, nil
		}
		var failure string
		switch {
		case evalErr != nil:
			failure = fmt.Sprintf("condition %q could not be evaluated: %v", conditionSource, evalErr)
		case !ok:
			failure = fmt.Sprintf("condition %q returned %T, want bool", conditionSource, value)
		default:
			failure = fmt.Sprintf("condition %q evaluated false", conditionSource)
		}
		if staticMessage != "" {
			return nil, xerr.Validation(staticMessage)
		}
		if message != nil {
			messageValue, messageErr := message(runCtx, env)
			if messageErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q could not be evaluated: %v", failure, messageExpressionSource, messageErr), messageErr)
			}
			text, isString := messageValue.(string)
			if !isString {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q returned %T, want string", failure, messageExpressionSource, messageValue))
			}
			if text != "" {
				return nil, xerr.Validation(text)
			}
		}
		return nil, xerr.Validation("assert: " + failure)
	}).Tag("guard", "assert").Build()
}

// ErrorGuardCase is one ordered error-recovery arm.
type ErrorGuardCase struct {
	Kind   xerr.Kind
	Else   bool
	Action action.AnyAction
}

// NewErrorGuard builds the shared `? on_error` recovery guard. terminal and
// environment callbacks keep the on_error runtime in its owning extension.
func NewErrorGuard(
	protected action.AnyAction,
	cases []ErrorGuardCase,
	terminal func(context.Context, error) error,
	environment func(any, error) map[string]any,
) action.AnyAction {
	lowered := append([]ErrorGuardCase(nil), cases...)
	return action.CatchAny("on_error.guard", protected, func(ctx context.Context, request any, primaryErr error) (any, error) {
		if terminalErr := terminal(ctx, primaryErr); terminalErr != nil {
			return nil, terminalErr
		}
		kind := xerr.From(primaryErr).Kind
		var selected *ErrorGuardCase
		for index := range lowered {
			if lowered[index].Else || lowered[index].Kind == kind {
				selected = &lowered[index]
				break
			}
		}
		if selected == nil {
			return nil, primaryErr
		}
		if selected.Action == nil {
			return nil, errors.New("on_error: recovery expression has no generated action")
		}
		handlerInput := environment(request, primaryErr)
		result, handlerErr := action.InvokeAny(ctx, selected.Action, handlerInput)
		if handlerErr != nil {
			return nil, fmt.Errorf("on_error recovery handler failed: %w", errors.Join(primaryErr, handlerErr))
		}
		return result, nil
	}).Tag("error", "recovery").Build()
}

// MatchCase is one ordered match arm. Evaluate is nil for default arms.
type MatchCase struct {
	Evaluate func(context.Context, map[string]any) (any, error)
	Default  bool
	Action   action.AnyAction
}

// NewMatch evaluates ordered match arms. The environment and subject callbacks
// preserve source and generated expression environment behavior.
func NewMatch(
	environment func(context.Context, any) map[string]any,
	subject func(context.Context, any, map[string]any) (any, error),
	cases []MatchCase,
) action.AnyAction {
	return action.New("match.evaluate", func(execCtx context.Context, input any) (any, error) {
		env := environment(execCtx, input)
		if subject != nil {
			subjectValue, err := subject(execCtx, input, env)
			if err != nil {
				return nil, err
			}
			env["__match_subject__"] = subjectValue
		}
		for index := range cases {
			current := &cases[index]
			if current.Default {
				if current.Action == nil {
					return nil, errors.New("generated match default arm has no body")
				}
				return action.InvokeAny(execCtx, current.Action, input)
			}
			if current.Evaluate == nil {
				continue
			}
			value, err := current.Evaluate(execCtx, env)
			if err != nil {
				continue
			}
			matched, ok := value.(bool)
			if !ok || !matched {
				continue
			}
			if current.Action == nil {
				return nil, errors.New("generated match arm has no body")
			}
			return action.InvokeAny(execCtx, current.Action, input)
		}
		return input, nil
	}).Tag("control", "match").Build()
}
