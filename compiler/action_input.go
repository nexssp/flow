package compiler

import (
	"maps"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler/secret"
)

// ActionInputIsolation lets an action declare that its explicit named arguments
// form the complete request. Flow still evaluates argument expressions against
// the current input, but does not copy unrelated input fields into that request.
type ActionInputIsolation interface {
	IsolateActionInput() bool
}

// ActionInputIsolated reports whether an action or one of its compiler wrappers
// declares that named arguments form the complete request.
func ActionInputIsolated(act action.AnyAction) bool {
	return actionIsolatesInput(act)
}

// MergeActionArguments builds the request used by an ordinary action call. It
// copies non-secret fields from a map input, places a non-map input under
// __root__, then overlays the explicit arguments. Isolated actions receive only
// the explicit arguments. The returned map is always fresh.
func MergeActionArguments(input any, arguments map[string]any, isolateInput bool) map[string]any {
	merged := make(map[string]any, len(arguments))
	mergeActionInput(merged, input, isolateInput, false)
	maps.Copy(merged, arguments)
	return merged
}

// IsStaticLiteral reports whether a parsed value is a literal with no runtime
// references, native typed values, or object spreads. Static maps and slices
// are checked recursively; nil represents the same null value as resolution.
func (v *Value) IsStaticLiteral() bool {
	if v == nil {
		return true
	}
	switch v.Kind {
	case ValueString:
		return !v.preserveString
	case ValueNumber, ValueBool, ValueNull:
		return true
	case ValueMap:
		if len(v.Spreads) != 0 {
			return false
		}
		for _, entry := range v.Map {
			if !entry.Value.IsStaticLiteral() {
				return false
			}
		}
		return true
	case ValueSlice:
		for _, item := range v.Slice {
			if !item.IsStaticLiteral() {
				return false
			}
		}
		return true
	case ValueBare, ValueRef, ValueTyped, ValueExpression:
		return false
	default:
		return false
	}
}

func mergeActionInput(dst map[string]any, input any, isolateInput, preserveInputSecrets bool) {
	if isolateInput {
		return
	}
	fields, _ := input.(map[string]any)
	if preserveInputSecrets {
		maps.Copy(dst, fields)
	} else {
		for key, value := range fields {
			if !secret.Contains(value) {
				dst[key] = value
			}
		}
	}
	if fields == nil && input != nil && (preserveInputSecrets || !secret.Contains(input)) {
		dst[ExpressionRootName] = input
	}
}

func actionIsolatesInput(act action.AnyAction) bool {
	for act != nil {
		if isolation, ok := act.(ActionInputIsolation); ok && isolation.IsolateActionInput() {
			return true
		}
		wrapper, ok := act.(ActionWrapper)
		if !ok {
			return false
		}
		act = wrapper.WrappedAction()
	}
	return false
}
