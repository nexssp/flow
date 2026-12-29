package on_error

import (
	"context"
	"fmt"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/match"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
)

func wrapFromMeta(meta map[string]any, inner action.AnyAction) (action.AnyAction, error) {
	cfg, _ := meta["on_error"].(Config)
	if len(cfg.Rules) == 0 && cfg.ElseTarget == "" {
		return inner, nil
	}
	return wrapWithExpressionCompiler("on_error", inner, cfg, compiler.ExpressionCompilerFromMeta(meta))
}

func wrapWithExpressionCompiler(name string, protected action.AnyAction, cfg Config, expressionCompiler compiler.ExpressionCompiler) (action.AnyAction, error) {
	conditions, err := compileRulesWithExpressionCompiler(cfg, expressionCompiler)
	if err != nil {
		return nil, err
	}
	return onerruntime.Wrap(name, protected, func(ctx context.Context, req any, err error) string {
		env := onerruntime.PipelineErrorEnvironment(ctx, req, err)
		return resolveTargetWithConditionsContext(ctx, cfg, env, conditions)
	}), nil
}

func recoverFn(
	ctx context.Context,
	req any,
	err error,
	cfg Config,
	conditions []match.ConditionCase,
) (any, error) {
	if terminalErr := onerruntime.TerminalRecoveryError(ctx, err); terminalErr != nil {
		return nil, terminalErr
	}
	env := onerruntime.PipelineErrorEnvironment(ctx, req, err)
	target := resolveTargetWithConditionsContext(ctx, cfg, env, conditions)
	return onerruntime.Recover(ctx, req, err, target)
}

func compileRulesWithExpressionCompiler(cfg Config, expressionCompiler compiler.ExpressionCompiler) ([]match.ConditionCase, error) {
	conditions := make([]match.ConditionCase, len(cfg.Rules))
	for i, rule := range cfg.Rules {
		program, err := compiler.CompileRuntimeExpression(rule.Condition, compiler.Position{}, expressionCompiler)
		if err != nil {
			return nil, fmt.Errorf("on_error rule %d: compile condition %q: %w", i+1, rule.Condition, err)
		}
		conditions[i].Expression = program
	}
	return conditions, nil
}

func resolveTargetWithConditionsContext(ctx context.Context, cfg Config, env map[string]any, conditions []match.ConditionCase) string {
	// on_error is deliberately tolerant: a condition that cannot be
	// evaluated against the current payload is treated as no-match, and
	// routing falls through to the next rule or to the else target.
	index := match.FirstMatchingCaseContext(ctx, conditions, env)
	if index >= 0 && index < len(cfg.Rules) {
		return cfg.Rules[index].Target
	}
	return cfg.ElseTarget
}
