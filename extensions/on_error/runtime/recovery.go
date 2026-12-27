package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/contracts"
)

// GeneratedTargetMetadataKey is retained for callers that constructed the
// earlier catch-all-only metadata shape.
const GeneratedTargetMetadataKey = "generated.on_error_target"

// GeneratedRoutingMetadataKey carries statically lowered @on_error routing
// without retaining directive or expression-parser types.
const GeneratedRoutingMetadataKey = "generated.on_error_routing"

// KindRule is one ordered generated route. Kind matches an exact Kernel error
// kind; Match is an optional direct-Go predicate for a lowered condition.
type KindRule struct {
	Kind   xerr.Kind
	Target string
	Match  func(context.Context, any, error) (bool, error)
}

// GeneratedRouting mirrors the source directive's ordered when rules and
// optional else target, but contains only values needed at runtime.
type GeneratedRouting struct {
	Rules      []KindRule
	ElseTarget string
}

// TargetResolver selects the action that handles a failure. Source execution
// may evaluate conditions; generated builds use a fixed target.
type TargetResolver func(context.Context, any, error) string

// Wrap applies the shared catch-and-recover behavior to a protected action.
// It deliberately leaves unmatched errors and terminal cancellation untouched.
func Wrap(name string, protected action.AnyAction, resolve TargetResolver) action.AnyAction {
	return action.CatchAny(name, protected, func(ctx context.Context, req any, err error) (any, error) {
		if terminalErr := TerminalRecoveryError(ctx, err); terminalErr != nil {
			return nil, terminalErr
		}
		if resolve == nil {
			return Recover(ctx, req, err, "")
		}
		return Recover(ctx, req, err, resolve(ctx, req, err))
	}).Build()
}

// Recover resolves and invokes one selected recovery action with the original
// request, preserving the recovered-error context and error-joining behavior.
func Recover(ctx context.Context, req any, err error, target string) (any, error) {
	if terminalErr := TerminalRecoveryError(ctx, err); terminalErr != nil {
		return nil, terminalErr
	}
	if target == "" {
		return nil, err
	}
	resolver := contracts.ActionResolverFromContext(ctx)
	if resolver == nil {
		return nil, xerr.Internal("on_error: no action resolver in context, cannot resolve " + target)
	}
	targetAction, ok := resolver.Action(target)
	if !ok {
		return nil, xerr.NotFound("on_error: target action " + target + " not found in registry")
	}

	recoveredError := &contracts.RecoveredError{Err: err, Kind: string(xerr.From(err).Kind)}
	recoveryCtx := contracts.WithRecoveredError(ctx, recoveredError)
	recovered, recoveryErr := action.InvokeAny(recoveryCtx, targetAction, req)
	if recoveryErr != nil {
		if target == "error.reraise" {
			return nil, err
		}
		return nil, errors.Join(err, recoveryErr)
	}
	return recovered, nil
}

// WrapStaticTarget applies catch-all routing to one fixed action name.
func WrapStaticTarget(protected action.AnyAction, target string) action.AnyAction {
	return Wrap("on_error", protected, func(context.Context, any, error) string { return target })
}

// WrapKindRouting applies ordered exact-kind routes through the same recovery
// path used by source execution. A missing match and empty else target preserve
// the original error.
func WrapKindRouting(protected action.AnyAction, routing GeneratedRouting) action.AnyAction {
	rules := append([]KindRule(nil), routing.Rules...)
	elseTarget := routing.ElseTarget
	return Wrap("on_error", protected, func(ctx context.Context, request any, err error) string {
		kind := xerr.From(err).Kind
		for _, rule := range rules {
			if rule.Match != nil {
				matched, matchErr := rule.Match(ctx, request, err)
				if matchErr == nil && matched {
					return rule.Target
				}
				continue
			}
			if kind == rule.Kind {
				return rule.Target
			}
		}
		return elseTarget
	})
}

// GeneratedPipelineWrapper reads statically lowered routing metadata. It is
// inert when the workflow has no @on_error directive.
func GeneratedPipelineWrapper(meta map[string]any, inner action.AnyAction) (action.AnyAction, error) {
	if _, hasLegacy := meta[GeneratedTargetMetadataKey]; hasLegacy {
		if _, hasRouting := meta[GeneratedRoutingMetadataKey]; hasRouting {
			return nil, errors.New("on_error: generated metadata contains both legacy and ordered routing")
		}
		value := meta[GeneratedTargetMetadataKey]
		target, ok := value.(string)
		if !ok || !validGeneratedTarget(target) {
			return nil, fmt.Errorf("on_error: invalid generated catch-all target metadata of type %T", value)
		}
		return WrapStaticTarget(inner, target), nil
	}

	value, exists := meta[GeneratedRoutingMetadataKey]
	if !exists {
		return inner, nil
	}
	routing, ok := value.(GeneratedRouting)
	if !ok {
		return nil, fmt.Errorf("on_error: invalid generated routing metadata of type %T", value)
	}
	if len(routing.Rules) == 0 && routing.ElseTarget == "" {
		return nil, errors.New("on_error: generated routing needs at least one kind rule or an else target")
	}
	for index, rule := range routing.Rules {
		if !validGeneratedTarget(rule.Target) {
			return nil, fmt.Errorf("on_error: generated rule %d has an invalid target", index+1)
		}
	}
	if routing.ElseTarget != "" && !validGeneratedTarget(routing.ElseTarget) {
		return nil, errors.New("on_error: generated else route has an invalid target")
	}
	return WrapKindRouting(inner, routing), nil
}

func validGeneratedTarget(target string) bool {
	return strings.TrimSpace(target) != "" && strings.TrimSpace(target) == target && !strings.ContainsAny(target, "\r\n")
}

// TerminalRecoveryError keeps caller cancellation from being swallowed by a
// catch-all recovery target.
func TerminalRecoveryError(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
