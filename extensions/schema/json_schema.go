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
