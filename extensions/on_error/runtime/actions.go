package runtime

import (
	"context"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/contracts"
)

// ErrorInfoAction returns a compact view of the error recovered by @on_error.
var ErrorInfoAction = action.New("error.info", func(ctx context.Context, _ any) (map[string]any, error) {
	recovered, ok := contracts.RecoveredErrorFrom(ctx)
	if !ok || recovered == nil {
		return nil, xerr.NotFound("no recovered error in context")
	}
	return map[string]any{
		"kind":    recovered.Kind,
		"message": recovered.Err.Error(),
	}, nil
}).
	Description("Return information about the recovered error").
	Tag("error", "recovery").
	Build()

// ErrorReraiseAction propagates the original error from either expression or
// directive recovery context.
var ErrorReraiseAction = action.New("error.reraise", func(ctx context.Context, req any) (any, error) {
	if m, ok := req.(map[string]any); ok {
		if errMap, ok := m["error"].(map[string]any); ok {
			if original, ok := errMap["original"].(error); ok && original != nil {
				return nil, original
			}
		}
	}
	if recovered, ok := contracts.RecoveredErrorFrom(ctx); ok && recovered != nil {
		return nil, recovered.Err
	}
	return nil, xerr.Internal("error.reraise: no recovered error available")
}).
	Description("Propagate the recovered error back up the pipeline").
	Tag("error", "recovery", "diverging").
	Build()

// ErrorPassthroughAction returns the original request in a directive recovery
// and unwraps the expression error environment when used there.
var ErrorPassthroughAction = action.New("error.passthrough", func(_ context.Context, req any) (any, error) {
	if m, ok := req.(map[string]any); ok {
		if errMap, ok := m["error"].(map[string]any); ok {
			if _, hasKind := errMap["kind"]; hasKind {
				if inner, hasInput := m["input"]; hasInput {
					return inner, nil
				}
			}
		}
	}
	return req, nil
}).
	Description("Return the original request, discarding the error envelope").
	Tag("error", "recovery").
	Build()

// Library returns the runtime action library without compile-time directives.
func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			ErrorInfoAction,
			ErrorReraiseAction,
			ErrorPassthroughAction,
		},
	}
}

const ID = "on_error"
