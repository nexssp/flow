package runner

import (
	"context"
	"fmt"
	"maps"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// GeneratedCommandTarget is one statically dispatched CLI command. Action is
// the pipeline lowered for the command, PipelineName is retained for runtime
// diagnostics, and HasSchema indicates that CLI request values must be merged
// into the JSON payload before the pipeline's request boundary applies
// defaults and validates required fields.
type GeneratedCommandTarget struct {
	PipelineName string
	HasSchema    bool
	Action       action.AnyAction
}

// NewGeneratedCommandDispatch builds the root action for a precompiled
// multi-command executable. Command selection is produced by generatedcli and
// carried in the run context; this action only routes to the statically bound
// pipeline and assembles the effective request.
func NewGeneratedCommandDispatch(targets map[string]GeneratedCommandTarget) action.AnyAction {
	return action.New("flow.generated.command.dispatch", func(ctx context.Context, input any) (any, error) {
		values, ok := generatedCLIValuesKey.From(ctx)
		if !ok {
			if target, exists := targets[""]; exists && target.Action != nil {
				return invokeGeneratedCommand(ctx, target, input, nil)
			}
			return nil, xerr.BadRequest("generated command dispatch: CLI values are missing from the run context")
		}
		target, exists := targets[values.Command]
		if !exists {
			return nil, xerr.BadRequest(fmt.Sprintf(
				"generated command dispatch: no target pipeline is registered for command %q", values.Command))
		}
		return invokeGeneratedCommand(ctx, target, input, values.Request)
	}).Build()
}

func invokeGeneratedCommand(ctx context.Context, target GeneratedCommandTarget, input any, request map[string]any) (any, error) {
	if target.Action == nil {
		return nil, xerr.Internal(fmt.Sprintf(
			"generated command dispatch: pipeline %q has no generated action", target.PipelineName))
	}
	effective := input
	if target.HasSchema {
		merged := make(map[string]any)
		if payload, ok := input.(map[string]any); ok {
			maps.Copy(merged, payload)
		}
		// Explicit CLI request values win over JSON payload members. Schema
		// defaults are applied later by the pipeline request boundary, so
		// required fields are checked only after CLI, payload, and defaults
		// have been merged.
		maps.Copy(merged, request)
		effective = merged
		ctx = generatedSchemaRootInputKey.With(ctx, merged)
	}
	return action.InvokeAny(ctx, target.Action, effective)
}
