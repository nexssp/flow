package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"maps"

	"github.com/nexssp/kernel/action"
	kernelstream "github.com/nexssp/kernel/stream"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
)

// GeneratedStreamOperator describes one parser-free stream operator step.
type GeneratedStreamOperator struct {
	Name   string
	Params func(context.Context, any) (map[string]any, error)
}

// NewGeneratedStreamAction resolves a stream source and its operators from the
// generated runtime bundle and collects the resulting stream.
//
//nolint:gocyclo // Resolves source/operator params, applies operators, and collects items.
func NewGeneratedStreamAction(
	position GeneratedPosition,
	sourceName string,
	sourceParams func(context.Context, any) (map[string]any, error),
	operators []GeneratedStreamOperator,
	boundaryName string,
) action.AnyAction {
	return action.New("stream.pipeline", func(ctx context.Context, input any) (any, error) {
		baseResolver := contracts.ActionResolverFromContext(ctx)
		resolver, ok := baseResolver.(compiler.CapabilityResolver)
		if !ok || resolver == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated stream %q has no execution resolver", sourceName))
		}
		source, ok := resolver.Stream(sourceName)
		if !ok {
			return nil, newGeneratedActionError(position, fmt.Errorf("stream %q is not registered in this generated executable", sourceName))
		}
		var sourceParamsValue map[string]any
		if sourceParams != nil {
			var err error
			sourceParamsValue, err = sourceParams(ctx, input)
			if err != nil {
				return nil, newGeneratedActionError(position, err)
			}
		}
		request := input
		if len(sourceParamsValue) > 0 {
			merged := make(map[string]any, len(sourceParamsValue)+8)
			maps.Copy(merged, sourceParamsValue)
			if input != nil {
				fields, err := generatedStreamRequestFields(input)
				if err != nil {
					return nil, xerr.Validation("configured stream source request: "+err.Error(), err)
				}
				maps.Copy(merged, fields)
			}
			request = merged
		}
		up, err := source.DoStreamAny(ctx, request)
		if err != nil {
			return nil, err
		}
		up = action.AnyStream(kernelstream.WithContext[any](ctx)(iter.Seq2[any, error](up)))
		streamName := sourceName
		if meta := source.Describe(); meta != nil && meta.Name != "" {
			streamName = meta.Name
		}
		for _, definition := range operators {
			named, ok := resolver.Operator(definition.Name)
			if !ok {
				return nil, newGeneratedActionError(position, fmt.Errorf("stream operator %q is not registered in this generated executable", definition.Name))
			}
			var params map[string]any
			if definition.Params != nil {
				var paramsErr error
				params, paramsErr = definition.Params(ctx, input)
				if paramsErr != nil {
					return nil, newGeneratedActionError(position, paramsErr)
				}
			}
			operator, buildErr := named.Build(params)
			if buildErr != nil {
				return nil, xerr.Validation("stream "+streamName+": operator "+definition.Name+": "+buildErr.Error(), buildErr)
			}
			operator = compiler.BindStreamOperatorContext(ctx, operator)
			up, err = operator.Apply(up)
			if err != nil {
				return nil, xerr.Internal("stream "+streamName+": operator "+operator.Name()+": "+err.Error(), err)
			}
		}
		if boundaryName != "collect" {
			return nil, newGeneratedActionError(position, fmt.Errorf("stream boundary %q is not supported in generated programs", boundaryName))
		}
		items := make([]any, 0, 8)
		var itemErr error
		up(func(item any, err error) bool {
			if err != nil {
				itemErr = err
				return false
			}
			items = append(items, item)
			return true
		})
		if itemErr != nil {
			return nil, itemErr
		}
		return items, nil
	}).Tag("stream").Build()
}

func generatedStreamRequestFields(req any) (map[string]any, error) {
	if fields, ok := req.(map[string]any); ok {
		return fields, nil
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request %T: %w", req, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("request type %T must encode as a JSON object: %w", req, err)
	}
	return fields, nil
}
