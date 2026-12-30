package runner

import (
	"context"
	"errors"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

// GeneratedPipelineOptions describes the typed signature lowered for a
// precompiled @pipeline declaration.
type GeneratedPipelineOptions struct {
	InputName        string
	RequestSchema    *schemaruntime.Schema
	RequestArray     bool
	RequestStrict    bool
	RequestItemType  string
	ResponseSchema   *schemaruntime.Schema
	ResponseArray    bool
	ResponseStrict   bool
	ResponseItemType string
}

// NewGeneratedPipeline wraps a statically lowered @pipeline body with the same
// isolated expression scope, typed input binding, and request/response schema
// boundary as source materialization.
func NewGeneratedPipeline(name string, position GeneratedPosition, inner action.AnyAction, options GeneratedPipelineOptions) action.AnyAction {
	if inner == nil {
		return action.New("pipeline", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated @pipeline has no body action"))
		}).Build()
	}
	if name == "" {
		name = "pipeline"
	}
	if options.InputName != "" {
		inner = generatedPipelineInputBinding(inner, options.InputName)
	}
	if options.hasSchemaBoundary() {
		inner = generatedPipelineSchemaBoundary(inner, options)
	}
	return action.Dynamic(compiler.WithExpressionScopeAction(inner)).Name(name).Build()
}

func (options GeneratedPipelineOptions) hasSchemaBoundary() bool {
	return options.RequestSchema != nil || options.RequestArray ||
		options.ResponseSchema != nil || options.ResponseArray
}

func generatedPipelineInputBinding(inner action.AnyAction, name string) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if err := compiler.BindPipelineInputValue(ctx, name, request); err != nil {
				return nil, xerr.Validation(err.Error())
			}
			return next(ctx, request)
		}
	}).Build()
}

func generatedPipelineSchemaBoundary(inner action.AnyAction, options GeneratedPipelineOptions) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, payload any) (any, error) {
			effective := payload
			if options.RequestSchema != nil || options.RequestArray {
				var err error
				effective, err = schemaruntime.ValidateRequestBoundary(ctx, schemaruntime.BoundaryOptions{
					Schema: options.RequestSchema, Array: options.RequestArray, Strict: options.RequestStrict, ItemType: options.RequestItemType,
				}, payload)
				if err != nil {
					return nil, err
				}
			}
			result, err := next(ctx, effective)
			if err != nil {
				return nil, err
			}
			if options.ResponseSchema != nil || options.ResponseArray {
				if err := schemaruntime.ValidateResponseBoundary(ctx, schemaruntime.BoundaryOptions{
					Schema: options.ResponseSchema, Array: options.ResponseArray, Strict: options.ResponseStrict, ItemType: options.ResponseItemType,
				}, result); err != nil {
					return nil, err
				}
			}
			return result, nil
		}
	}).Build()
}
