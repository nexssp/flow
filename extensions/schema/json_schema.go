package schema

import (
	"slices"
	"strings"
)

// JSONSchemaOptions controls conversion of a Flow schema to JSON Schema.
type JSONSchemaOptions struct {
	// Strict closes declared object schemas with additionalProperties: false.
	// Explicit map fields remain open because arbitrary keys are their purpose.
	Strict bool
}

// ToJSONSchema converts a Flow schema to a recursive JSON Schema object.
// It preserves the historical non-strict default; use
// ToJSONSchemaWithOptions when callers need strict object schemas.
func ToJSONSchema(s Schema) map[string]any {
	return ToJSONSchemaWithOptions(s, JSONSchemaOptions{})
}

// ToJSONSchemaWithOptions converts a Flow schema and its linked nested schemas
// to JSON Schema. Strict mode rejects undeclared keys on declared objects while
// preserving the open-key semantics of explicit map fields.
func ToJSONSchemaWithOptions(s Schema, options JSONSchemaOptions) map[string]any {
	return jsonSchemaObject(s, options)
}

// ToJSONSchemaType converts a supported scalar Flow type to JSON Schema.
func ToJSONSchemaType(typeName string) (map[string]any, bool) {
	if !IsScalarTypeName(typeName) {
		return nil, false
	}
	field := Field{Type: typeName}
	classifyFieldType(&field)
	return jsonSchemaField(&field, JSONSchemaOptions{}), true
}

// ToJSONSchemaBoundary converts a Flow schema boundary to JSON Schema. For an
// array of scalar values, itemType supplies the item type when schema is nil.
func ToJSONSchemaBoundary(schema *Schema, array bool, itemType string, options JSONSchemaOptions) map[string]any {
	var value map[string]any
	switch {
	case schema != nil:
		value = ToJSONSchemaWithOptions(*schema, options)
	case array:
		var ok bool
		value, ok = ToJSONSchemaType(itemType)
		if !ok {
			return nil
		}
	default:
		return nil
	}
	if !array {
		return value
	}
	return map[string]any{
		"type":  "array",
		"items": value,
	}
}

// JSONSchemaBinding carries an immutable JSON Schema snapshot with an action.
type JSONSchemaBinding struct {
	jsonSchema map[string]any
}

// NewJSONSchemaBinding snapshots schema so callers cannot mutate the binding.
func NewJSONSchemaBinding(schema map[string]any) JSONSchemaBinding {
	return JSONSchemaBinding{jsonSchema: cloneJSONSchema(schema)}
}

func (JSONSchemaBinding) String() string { return "flow:json-schema" }

// JSONSchema returns a detached copy of the bound JSON Schema.
func (binding JSONSchemaBinding) JSONSchema() map[string]any {
	return cloneJSONSchema(binding.jsonSchema)
}

func cloneJSONSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	cloned := make(map[string]any, len(schema))
	for key, value := range schema {
		cloned[key] = cloneJSONSchemaValue(value)
	}
	return cloned
}

func cloneJSONSchemaValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneJSONSchema(value)
	case []any:
		cloned := make([]any, len(value))
		for index, item := range value {
			cloned[index] = cloneJSONSchemaValue(item)
		}
		return cloned
	case []string:
		return slices.Clone(value)
	default:
		return value
	}
}

func jsonSchemaObject(s Schema, options JSONSchemaOptions) map[string]any {
	properties := make(map[string]any, len(s.Fields))
	var required []string
	for index := range s.Fields {
		field := &s.Fields[index]
		properties[field.JSONName] = jsonSchemaField(field, options)
		if fieldIsRequired(*field) {
			required = append(required, field.JSONName)
		}
	}
	result := map[string]any{
		"type":       typeObject,
		"properties": properties,
	}
	if len(required) > 0 {
		result["required"] = required
	}
	if options.Strict {
		result["additionalProperties"] = false
	}
	return result
}

func jsonSchemaField(field *Field, options JSONSchemaOptions) map[string]any {
	var result map[string]any
	switch {
	case field.Map:
		// Flow validates map fields as objects but does not inspect their values.
		// Keep arbitrary values valid instead of advertising a stronger contract.
		result = map[string]any{
			"type":                 typeObject,
			"additionalProperties": true,
		}
	case field.NestedSchema != nil:
		result = jsonSchemaObject(*field.NestedSchema, options)
	default:
		result = jsonSchemaKind(field.Kind)
		if field.Kind == KindStruct && options.Strict {
			result["additionalProperties"] = false
		}
	}

	enumSchema := result
	if field.Slice {
		result = map[string]any{
			"type":  "array",
			"items": enumSchema,
		}
	}
	if field.Pointer {
		addJSONSchemaNullType(result)
	}
	if description := fieldDescription(field); description != "" {
		result["description"] = description
	}
	if field.Kind == KindSecret {
		result["writeOnly"] = true
		result["format"] = "password"
	}
	if defaultValue, hasDefault, err := fieldDefaultValue(*field); hasDefault && err == nil {
		result["default"] = defaultValue
	}
	if enum := fieldEnumValues(field); len(enum) > 0 {
		if field.Pointer && !field.Slice {
			values := make([]any, 0, len(enum)+1)
			for _, value := range enum {
				values = append(values, value)
			}
			values = append(values, nil)
			enumSchema["enum"] = values
		} else {
			enumSchema["enum"] = enum
		}
	}
	return result
}

func jsonSchemaKind(kind Kind) map[string]any {
	result := make(map[string]any, 1)
	switch kind {
	case KindString, KindSecret:
		result["type"] = typeString
	case KindInt, KindFloat:
		// Flow currently accepts fractional numeric values for KindInt, so keep
		// its JSON Schema representation compatible with runtime validation.
		result["type"] = typeNumber
	case KindDuration:
		result["type"] = "integer"
	case KindBool:
		result["type"] = "boolean"
	case KindStruct:
		result["type"] = typeObject
	case KindAny:
		// Any accepts all JSON types, so it must not carry a type restriction.
	}
	return result
}

func fieldDescription(field *Field) string {
	if description := field.Tags["usage"]; description != "" {
		return description
	}
	return field.Tags["description"]
}

func fieldEnumValues(field *Field) []string {
	if len(field.EnumValues) > 0 {
		return field.EnumValues
	}
	if raw := field.Tags["enum"]; raw != "" {
		var values []string
		for item := range strings.SplitSeq(raw, ",") {
			if value := strings.TrimSpace(item); value != "" {
				values = append(values, value)
			}
		}
		return values
	}
	return nil
}

func addJSONSchemaNullType(schema map[string]any) {
	switch value := schema["type"].(type) {
	case string:
		schema["type"] = []string{value, "null"}
	case []string:
		if slices.Contains(value, "null") {
			return
		}
		schema["type"] = append(value, "null")
	}
}
