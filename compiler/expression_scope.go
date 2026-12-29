package compiler

import (
	"context"

	"github.com/expr-lang/expr/builtin"
	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/flowruntime"
	"github.com/nexssp/flow/internal/identifier"
)

// ValidateExpressionBindingName checks the lexical identifier accepted by
// `as name`.
func ValidateExpressionBindingName(name string) error {
	return flowruntime.ValidateExpressionBindingName(name)
}

// ExpressionBuiltinCollision reports identifiers that Flow's expression scope
// already gives a builtin or operator meaning to.
func ExpressionBuiltinCollision(name string) (kind string, collides bool) {
	if _, isBuiltin := builtin.Index[name]; isBuiltin {
		return "expression built-in", true
	}
	switch name {
	case "not", "in", "or", "and", "matches", "contains", "startsWith", "endsWith", "let", "if", "else":
		return "expression keyword", true
	}
	return "", false
}

func isExpressionIdentContinue(char byte) bool {
	return identifier.IsContinueByte(char)
}

func WithExpressionScope(ctx context.Context, input any) context.Context {
	return flowruntime.WithExpressionScope(ctx, input)
}

func WithChildExpressionScope(ctx context.Context) context.Context {
	return flowruntime.WithChildExpressionScope(ctx)
}

func HasExpressionScope(ctx context.Context) bool {
	return flowruntime.HasExpressionScope(ctx)
}

func CachedExpressionInputView(ctx context.Context, key string, build func(any) any) (any, bool) {
	return flowruntime.CachedExpressionInputView(ctx, key, build)
}

func ExpressionBindingNames(ctx context.Context) []string {
	return flowruntime.ExpressionBindingNames(ctx)
}

func ExpressionScopeValues(ctx context.Context) (input any, bindings map[string]any, ok bool) {
	return flowruntime.ExpressionScopeValues(ctx)
}

func BindExpressionValue(ctx context.Context, name string, value any) error {
	return flowruntime.BindExpressionValue(ctx, name, value)
}

func BindPipelineInputValue(ctx context.Context, name string, value any) error {
	return flowruntime.BindPipelineInputValue(ctx, name, value)
}

func ExpressionPipelineInputBindingNames(ctx context.Context) map[string]struct{} {
	return flowruntime.ExpressionPipelineInputBindingNames(ctx)
}

func MarkExpressionBindingUnavailable(ctx context.Context, name string) {
	flowruntime.MarkExpressionBindingUnavailable(ctx, name)
}

func ExpressionUnavailableBindingNames(ctx context.Context) []string {
	return flowruntime.ExpressionUnavailableBindingNames(ctx)
}

func WithExpressionScopeAction(inner action.AnyAction) action.AnyAction {
	return flowruntime.WithExpressionScopeAction(inner)
}

func WithChildExpressionScopeAction(inner action.AnyAction) action.AnyAction {
	return flowruntime.WithChildExpressionScopeAction(inner)
}

func mergeExpressionScope(ctx context.Context, env map[string]any) map[string]any {
	return flowruntime.MergeExpressionScope(ctx, env)
}
