package generatedeach

import (
	"context"
	"reflect"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/nodes_distribute"
)

// New builds Flow's `each` fan-out. Items run through body with isolated child
// expression scopes, results preserve input order, and concurrency bounds the
// number of in-flight items.
func New(concurrency int, body action.AnyAction) action.AnyAction {
	if body == nil {
		return action.New("each.map", func(context.Context, any) (any, error) {
			return nil, xerr.Validation("each: block must contain a Flow expression")
		}).Tag("control", "each", "fanout").Build()
	}
	itemAction := action.New("each.item", func(itemCtx context.Context, item any) (any, error) {
		return action.InvokeAny(compiler.WithChildExpressionScope(itemCtx), body, item)
	}).Tag("control", "each_item").Build()

	return action.New("each.map", func(runCtx context.Context, input any) (any, error) {
		items, err := eachItems(input)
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

func eachItems(input any) ([]any, error) {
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
