package compiler

import (
	"reflect"

	"github.com/nexssp/flow/flowruntime"
)

// BuildSelectionPlan builds the runtime selection plan for a binding from
// its selection block and the producer output descriptor recorded by typed
// analysis. Struct producers resolve fields to precomputed index paths
// (zero per-step reflection); dynamic producers get a name-based plan.
// Returns nil when the binding has no selection.
func BuildSelectionPlan(binding *BindingExpr) *flowruntime.SelectionPlan {
	if !binding.HasSelection() {
		return nil
	}
	plan := &flowruntime.SelectionPlan{}
	producerType := binding.SelectionProducerType()
	if producerType != nil {
		plan.StructType = producerType
	}
	optional := make(map[string]bool)
	// A field is optional only when the slimmed contract explicitly says
	// so (schema field without `!`). When no descriptor was recorded
	// (dynamic producer), fields default to required so a missing key
	// errors at runtime instead of silently vanishing.
	described := false
	if descriptor := binding.SelectionType(); descriptor != nil && descriptor.Object != nil {
		described = true
		for name, contract := range descriptor.Object.Fields {
			optional[name] = !contract.Required
		}
	}
	for _, field := range binding.Selection {
		entry := flowruntime.SelectionFieldPlan{New: field.New, Old: field.Old, Optional: described && optional[field.New]}
		if producerType != nil {
			if index, found := structFieldIndexByJSONName(producerType, field.Old); found {
				entry.Index = index
			}
		}
		plan.Fields = append(plan.Fields, entry)
	}
	return plan
}

// structFieldIndexByJSONName resolves a JSON field name to its index path
// using the same field discovery as object contracts (jsonTypeFields), so
// compile-time checks and runtime reads always agree.
func structFieldIndexByJSONName(structType reflect.Type, name string) ([]int, bool) {
	for structType.Kind() == reflect.Pointer {
		structType = structType.Elem()
	}
	if structType.Kind() != reflect.Struct {
		return nil, false
	}
	fields, err := jsonTypeFields(structType)
	if err != nil {
		return nil, false
	}
	for _, field := range fields {
		if field.name == name {
			return append([]int(nil), field.index...), true
		}
	}
	return nil, false
}
