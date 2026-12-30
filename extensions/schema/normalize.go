package schema

import schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"

// NormalizeObject returns the JSON-visible fields of value as a generic object.
func NormalizeObject(value any) (map[string]any, error) {
	return schemaruntime.NormalizeObject(value)
}

// NormalizeArray returns the JSON-visible elements of value as generic values.
func NormalizeArray(value any) ([]any, error) {
	return schemaruntime.NormalizeArray(value)
}
