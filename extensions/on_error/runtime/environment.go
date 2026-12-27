package runtime

import (
	"context"
	"errors"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

// ErrorMetadata returns the error fields exposed to @on_error conditions and
// recovery handlers.
func ErrorMetadata(err error) map[string]any {
	kind := string(xerr.From(err).Kind)
	message := err.Error()
	var cause error
	var details xerr.ValidationDetails
	if appErr, ok := errors.AsType[*xerr.AppError](err); ok {
		if appErr.Message != "" {
			message = appErr.Message
		}
		cause = appErr.Cause
		details = appErr.ValidationDetails
	}
	if cause == nil {
		cause = errors.Unwrap(err)
	}
	return map[string]any{
		"kind":     kind,
		"message":  message,
		"original": err,
		"cause":    cause,
		"details":  details,
	}
}

// PipelineErrorEnvironment builds the environment used to evaluate @on_error
// conditions. It exposes the original request, error metadata, xerr.Kind*
// symbols, local @symbols namespaces, and expression-scope bindings without
// linking Flow's expression parser.
func PipelineErrorEnvironment(ctx context.Context, input any, err error) map[string]any {
	environment := map[string]any{
		"input": input,
		"error": ErrorMetadata(err),
	}
	merged := compiler.MergeSymbolNamespaces(ctx, environment)
	if local := compiler.LocalSymbolsFrom(ctx); local != nil {
		if _, hasXErr := local["xerr"]; hasXErr {
			return merged
		}
	}
	symbols := make(map[string]any, len(xerr.AllKinds()))
	for _, kind := range xerr.AllKinds() {
		symbols["Kind"+string(kind)] = string(kind)
	}
	merged["xerr"] = symbols
	return merged
}

// RecoveryActionEnvironment builds the request passed to an @on_error guard's
// recovery expression: the original request fields, the request as input, and
// the recovered error metadata.
func RecoveryActionEnvironment(input any, err error) map[string]any {
	environment := compiler.BuildEnv(input)
	environment["input"] = input
	environment["error"] = ErrorMetadata(err)
	return environment
}

// GeneratedConditionMatched applies @on_error's source matching rule to one
// generated condition result: errors and non-boolean values do not match.
func GeneratedConditionMatched(value any, err error) bool {
	if err != nil {
		return false
	}
	condition, ok := value.(bool)
	return ok && condition
}
