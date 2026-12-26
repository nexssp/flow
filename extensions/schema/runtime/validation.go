// Package runtime contains parser-free schema validation primitives used by
// statically generated Flow programs. Its descriptors model scalar fields and
// explicitly linked nested schemas without requiring a Flow parser.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/validation"
)

type Kind uint8

const (
	KindString Kind = iota
	KindNumber
	KindBool
	KindAny
	KindDuration
	KindObject
)

type Field struct {
	Name       string
	JSONName   string
	Kind       Kind
	Slice      bool
	Nested     *Schema
	Required   bool
	Validate   string
	HasDefault bool
	Default    any
}

type Schema struct {
	Name   string
	Fields []Field
}

// NewValidateAction creates the same action behavior as the source schema
// extension's materialized <Name>.validate action.
func NewValidateAction(schema Schema) action.AnyAction {
	return action.New(schema.Name+".validate", func(ctx context.Context, input any) (any, error) {
		if input == nil {
			return nil, xerr.BadRequest("schema: payload is nil")
		}
		return ApplyDefaultsAndValidate(ctx, schema, input)
	}).Description("Validate payload against " + schema.Name).Build()
}

// ApplyDefaultsAndValidate copies an object, applies defaults only to absent
// keys, and reproduces the scalar validation semantics of extensions/schema.
// Defaults containing JSON maps or slices are copied per call so a downstream
// action cannot mutate a later execution's default.
func ApplyDefaultsAndValidate(ctx context.Context, schema Schema, payload any) (map[string]any, error) {
	input, ok := payload.(map[string]any)
	if !ok {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: expected object, got %T", schema.Name, payload))
	}

	values := make(map[string]any, len(input)+len(schema.Fields))
	maps.Copy(values, input)
	for _, field := range schema.Fields {
		if _, present := values[field.JSONName]; present || !field.HasDefault {
			continue
		}
		values[field.JSONName] = cloneDefault(field.Default)
	}
	if err := validateNestedFields(ctx, schema, values); err != nil {
		return nil, err
	}

	var details xerr.ValidationDetails
	for _, field := range schema.Fields {
		value, present := values[field.JSONName]
		if !present {
			if field.Required || hasTopLevelValidationTag(field.Validate, "required") {
				details = append(details, xerr.ValidationDetail{
					Field:      field.JSONName,
					Validation: "required",
					Value:      "is required",
				})
			}
			continue
		}

		if detail, bad := checkFieldKind(field, value); bad {
			details = append(details, detail)
			continue
		}
		if field.Validate == "" {
			continue
		}
		if err := validation.Var(ctx, value, field.Validate); err != nil {
			details = append(details, detailsFromVarError(err, field.JSONName)...)
		}
	}

	if len(details) == 0 {
		return values, nil
	}
	var message strings.Builder
	message.WriteString("schema ")
	message.WriteString(schema.Name)
	message.WriteString(" failed:")
	for _, detail := range details {
		message.WriteString("\n    • field ")
		fmt.Fprintf(&message, "%q", detail.Field)
		message.WriteByte(' ')
		if detail.Value != "" {
			message.WriteString(detail.Value)
		} else {
			message.WriteString("failed ")
			message.WriteString(detail.Validation)
			message.WriteString(" check")
		}
	}
	return nil, &xerr.AppError{
		Kind:              xerr.KindValidation,
		Message:           message.String(),
		ValidationDetails: details,
	}
}

func checkFieldKind(field Field, value any) (xerr.ValidationDetail, bool) {
	detail := xerr.ValidationDetail{Field: field.JSONName}
	if field.Slice {
		reflected := reflect.ValueOf(value)
		if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
			detail.Validation = "slice"
			detail.Value = fmt.Sprintf("must be an array (got %s)", friendlyType(value))
			return detail, true
		}
		return detail, false
	}

	switch field.Kind {
	case KindString:
		if _, ok := value.(string); !ok {
			detail.Validation = "string"
			detail.Value = fmt.Sprintf("must be a string (got %s)", friendlyType(value))
			return detail, true
		}
	case KindNumber:
		switch value.(type) {
		case int, int8, int16, int32, int64,
			uint, uint8, uint16, uint32, uint64,
			float32, float64:
		default:
			detail.Validation = "number"
			detail.Value = fmt.Sprintf("must be a number (got %s)", friendlyType(value))
			return detail, true
		}
	case KindBool:
		if _, ok := value.(bool); !ok {
			detail.Validation = "bool"
			detail.Value = fmt.Sprintf("must be a boolean (got %s)", friendlyType(value))
			return detail, true
		}
	case KindDuration:
		if _, ok := value.(time.Duration); !ok {
			detail.Validation = "duration"
			detail.Value = fmt.Sprintf("must be a duration (got %s)", friendlyType(value))
			return detail, true
		}
	case KindObject:
		if _, ok := value.(map[string]any); !ok {
			detail.Validation = "object"
			detail.Value = fmt.Sprintf("must be an object (got %s)", friendlyType(value))
			return detail, true
		}
	case KindAny:
	default:
		detail.Validation = "kind"
		detail.Value = fmt.Sprintf("unsupported generated schema kind %d", field.Kind)
		return detail, true
	}
	return detail, false
}

func validateNestedFields(ctx context.Context, schema Schema, values map[string]any) error {
	for _, field := range schema.Fields {
		if field.Nested == nil {
			continue
		}
		value, present := values[field.JSONName]
		if !present {
			continue
		}
		if field.Slice {
			reflected := reflect.ValueOf(value)
			if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
				continue
			}
			effective := make([]any, reflected.Len())
			for index := range reflected.Len() {
				item, err := nestedObject(ctx, schema, field, reflected.Index(index).Interface(), fmt.Sprintf("%s[%d]", field.JSONName, index))
				if err != nil {
					return err
				}
				effective[index] = item
			}
			values[field.JSONName] = preserveNestedSliceType(value, effective)
			continue
		}
		if _, isObject := value.(map[string]any); !isObject {
			continue
		}
		item, err := nestedObject(ctx, schema, field, value, field.JSONName)
		if err != nil {
			return err
		}
		values[field.JSONName] = item
	}
	return nil
}

func nestedObject(ctx context.Context, parent Schema, field Field, value any, path string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: field %q must be an object (got %s)", parent.Name, path, friendlyType(value)))
	}
	effective, err := ApplyDefaultsAndValidate(ctx, *field.Nested, object)
	if err != nil {
		return nil, fmt.Errorf("schema %s field %q: %w", parent.Name, path, err)
	}
	return effective, nil
}

func preserveNestedSliceType(original any, values []any) any {
	reflected := reflect.ValueOf(original)
	if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
		return values
	}
	result := reflect.MakeSlice(reflected.Type(), len(values), len(values))
	for index, value := range values {
		item := reflect.ValueOf(value)
		if !item.IsValid() || !item.Type().AssignableTo(reflected.Type().Elem()) {
			return values
		}
		result.Index(index).Set(item)
	}
	return result.Interface()
}

func friendlyType(value any) string {
	if value == nil {
		return "null"
	}
	kind := reflect.ValueOf(value).Kind()
	if kind == reflect.Slice {
		return "array"
	}
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return "number"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func detailsFromVarError(err error, fieldName string) xerr.ValidationDetails {
	var appErr *xerr.AppError
	if errors.As(err, &appErr) && appErr != nil && len(appErr.ValidationDetails) > 0 {
		out := make(xerr.ValidationDetails, 0, len(appErr.ValidationDetails))
		for _, detail := range appErr.ValidationDetails {
			if detail.Field == "" {
				detail.Field = fieldName
			}
			out = append(out, detail)
		}
		return out
	}
	return xerr.ValidationDetails{{
		Field:      fieldName,
		Validation: "custom",
		Value:      err.Error(),
	}}
}

func hasTopLevelValidationTag(tag, name string) bool {
	for part := range strings.SplitSeq(tag, ",") {
		rule := strings.TrimSpace(part)
		if rule == "dive" {
			return false
		}
		if rule == name {
			return true
		}
	}
	return false
}

func cloneDefault(value any) any {
	switch value := value.(type) {
	case map[string]any:
		clone := make(map[string]any, len(value))
		for key, child := range value {
			clone[key] = cloneDefault(child)
		}
		return clone
	case []any:
		clone := make([]any, len(value))
		for index, child := range value {
			clone[index] = cloneDefault(child)
		}
		return clone
	default:
		return value
	}
}
