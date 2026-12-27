package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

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
				effective, err = generatedPipelineValidateRequest(ctx, options, payload)
				if err != nil {
					return nil, err
				}
			}
			result, err := next(ctx, effective)
			if err != nil {
				return nil, err
			}
			if options.ResponseSchema != nil || options.ResponseArray {
				if err := generatedPipelineValidateResponse(ctx, options, result); err != nil {
					return nil, err
				}
			}
			return result, nil
		}
	}).Build()
}

func generatedPipelineValidateRequest(ctx context.Context, options GeneratedPipelineOptions, payload any) (any, error) {
	if options.RequestArray {
		items, err := generatedPipelineArray(payload)
		if err != nil {
			return nil, err
		}
		if options.RequestSchema != nil {
			effective := make([]any, len(items))
			for index, item := range items {
				values, err := schemaruntime.ApplyDefaultsAndValidate(ctx, *options.RequestSchema, item)
				if err != nil {
					return nil, fmt.Errorf("request array item [%d]: %w", index, err)
				}
				if options.RequestStrict {
					if err := generatedPipelineRejectUnknownFields(*options.RequestSchema, values); err != nil {
						return nil, fmt.Errorf("request array item [%d]: %w", index, err)
					}
				}
				effective[index] = values
			}
			return effective, nil
		}
		for index, item := range items {
			if err := schemaruntime.ValidateScalarValue(options.RequestItemType, item); err != nil {
				return nil, fmt.Errorf("request array item [%d]: %w", index, err)
			}
		}
		return payload, nil
	}
	if options.RequestSchema == nil {
		return payload, nil
	}
	normalized, err := generatedPipelineStructAsObject(payload)
	if err != nil {
		return nil, err
	}
	effective, err := schemaruntime.ApplyDefaultsAndValidate(ctx, *options.RequestSchema, normalized)
	if err != nil {
		return nil, err
	}
	if options.RequestStrict {
		if err := generatedPipelineRejectUnknownFields(*options.RequestSchema, effective); err != nil {
			return nil, err
		}
	}
	return effective, nil
}

func generatedPipelineValidateResponse(ctx context.Context, options GeneratedPipelineOptions, result any) error {
	if options.ResponseArray {
		items, err := generatedPipelineArray(result)
		if err != nil {
			return err
		}
		for index, item := range items {
			var itemErr error
			if options.ResponseSchema != nil {
				itemErr = schemaruntime.ValidateWithoutDefaults(ctx, *options.ResponseSchema, item)
				if itemErr == nil && options.ResponseStrict {
					itemErr = generatedPipelineRejectUnknownFields(*options.ResponseSchema, item)
				}
			} else {
				itemErr = schemaruntime.ValidateScalarValue(options.ResponseItemType, item)
			}
			if itemErr != nil {
				return fmt.Errorf("response array item [%d]: %w", index, itemErr)
			}
		}
		return nil
	}
	if options.ResponseSchema == nil {
		return nil
	}
	normalized, err := generatedPipelineObject(result)
	if err != nil {
		return err
	}
	if err := schemaruntime.ValidateWithoutDefaults(ctx, *options.ResponseSchema, normalized); err != nil {
		return err
	}
	if options.ResponseStrict {
		return generatedPipelineRejectUnknownFields(*options.ResponseSchema, normalized)
	}
	return nil
}

func generatedPipelineStructAsObject(payload any) (any, error) {
	value := reflect.ValueOf(payload)
	for value.IsValid() && value.Kind() == reflect.Pointer && !value.IsNil() {
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return payload, nil
	}
	normalized, err := generatedPipelineObject(payload)
	if err != nil {
		return nil, err
	}
	return normalized, nil
}

func generatedPipelineObject(value any) (map[string]any, error) {
	if object, ok := value.(map[string]any); ok {
		return object, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: encode object: %v", err))
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, xerr.Validation(fmt.Sprintf("schema: expected object, got %T", value))
	}
	var object map[string]any
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: decode object: %v", err))
	}
	return object, nil
}

func generatedPipelineArray(value any) ([]any, error) {
	if items, ok := value.([]any); ok {
		return items, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: encode array: %v", err))
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, xerr.Validation(fmt.Sprintf("schema: expected array, got %T", value))
	}
	var items []any
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: decode array: %v", err))
	}
	return items, nil
}

func generatedPipelineRejectUnknownFields(schema schemaruntime.Schema, payload any) error {
	values, ok := payload.(map[string]any)
	if !ok {
		return nil
	}
	known := make(map[string]struct{}, len(schema.Fields))
	for index := range schema.Fields {
		known[schema.Fields[index].JSONName] = struct{}{}
	}
	var unknown []string
	for name := range values {
		if _, exists := known[name]; !exists {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return xerr.Validation(fmt.Sprintf("schema %s failed: unknown fields %q", schema.Name, unknown))
}
