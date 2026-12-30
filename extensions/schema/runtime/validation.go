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
	"slices"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/validation"

	"github.com/nexssp/flow/compiler/secret"
)

type Kind uint8

const (
	KindString Kind = iota
	KindNumber
	KindBool
	KindAny
	KindDuration
	KindObject
	KindSecret
)

type Field struct {
	Name       string
	JSONName   string
	Kind       Kind
	Slice      bool
	Map        bool
	Pointer    bool
	Nested     *Schema
	EnumValues []string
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
	}).Description("Validate payload against "+schema.Name).Tag("schema", "validation", "preserves_input").Build()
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
	if err := validateNestedFields(ctx, schema, values, true); err != nil {
		return nil, err
	}
	if err := normalizeSecretFields(schema, values); err != nil {
		return nil, err
	}
	if err := validateValues(ctx, schema, values); err != nil {
		return nil, err
	}
	return values, nil
}

// ValidateWithoutDefaults validates an object without adding defaults or
// changing the payload. It mirrors extensions/schema.ValidateWithoutDefaults.
func ValidateWithoutDefaults(ctx context.Context, schema Schema, payload any) error {
	input, ok := payload.(map[string]any)
	if !ok {
		return xerr.Validation(fmt.Sprintf("schema %s: expected object, got %T", schema.Name, payload))
	}
	if err := validateValues(ctx, schema, input); err != nil {
		return err
	}
	return validateNestedFields(ctx, schema, input, false)
}

func validateValues(ctx context.Context, schema Schema, values map[string]any) error {
	var details xerr.ValidationDetails
	for _, field := range schema.Fields {
		value, present := values[field.JSONName]
		if !present {
			if field.Required || HasTopLevelValidationTag(field.Validate, "required") {
				details = append(details, xerr.ValidationDetail{
					Field:      field.JSONName,
					Validation: "required",
					Value:      "is required",
				})
			}
			continue
		}

		if detail, bad := CheckFieldKind(field, value); bad {
			details = append(details, detail)
			continue
		}
		if detail, bad := CheckEnumMembership(field, value); bad {
			details = append(details, detail)
			continue
		}
		if field.Kind == KindSecret {
			secretValue, _ := value.(secret.Value)
			if HasTopLevelValidationTag(field.Validate, "required") && secret.IsEmpty(secretValue) {
				details = append(details, xerr.ValidationDetail{Field: field.JSONName, Validation: "required", Value: "is required"})
			}
			continue
		}
		if field.Validate == "" {
			continue
		}
		if err := validation.Var(ctx, value, field.Validate); err != nil {
			details = append(details, DetailsFromVarError(err, field.JSONName)...)
		}
	}

	if len(details) == 0 {
		return nil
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
	return &xerr.AppError{
		Kind:              xerr.KindValidation,
		Message:           message.String(),
		ValidationDetails: details,
	}
}

// CheckFieldKind compares a runtime value against a generated schema field.
func CheckFieldKind(field Field, value any) (xerr.ValidationDetail, bool) {
	detail := xerr.ValidationDetail{Field: field.JSONName}
	if field.Pointer && value == nil {
		return detail, false
	}
	if field.Slice {
		reflected := reflect.ValueOf(value)
		if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
			detail.Validation = "slice"
			detail.Value = fmt.Sprintf("must be an array (got %s)", FriendlyType(value))
			return detail, true
		}
		return detail, false
	}
	if mapDetail, bad := checkMapFieldKind(field, value); bad {
		return mapDetail, true
	}

	switch field.Kind {
	case KindString:
		if _, ok := value.(string); !ok {
			detail.Validation = scalarTypeString
			detail.Value = fmt.Sprintf("must be a string (got %s)", FriendlyType(value))
			return detail, true
		}
	case KindNumber:
		switch value.(type) {
		case int, int8, int16, int32, int64,
			uint, uint8, uint16, uint32, uint64,
			float32, float64:
		default:
			detail.Validation = "number"
			detail.Value = fmt.Sprintf("must be a number (got %s)", FriendlyType(value))
			return detail, true
		}
	case KindBool:
		if _, ok := value.(bool); !ok {
			detail.Validation = "bool"
			detail.Value = fmt.Sprintf("must be a boolean (got %s)", FriendlyType(value))
			return detail, true
		}
	case KindDuration:
		if _, ok := value.(time.Duration); !ok {
			detail.Validation = scalarTypeDuration
			detail.Value = fmt.Sprintf("must be a duration (got %s)", FriendlyType(value))
			return detail, true
		}
	case KindObject:
		if _, ok := value.(map[string]any); !ok {
			detail.Validation = "object"
			detail.Value = fmt.Sprintf("must be an object (got %s)", FriendlyType(value))
			return detail, true
		}
	case KindSecret:
		if _, ok := value.(secret.Value); !ok {
			detail.Validation = scalarTypeSecret
			detail.Value = fmt.Sprintf("must be a secret value (got %s)", FriendlyType(value))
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

func checkMapFieldKind(field Field, value any) (xerr.ValidationDetail, bool) {
	if !field.Map {
		return xerr.ValidationDetail{}, false
	}
	if _, ok := value.(map[string]any); !ok {
		return xerr.ValidationDetail{
			Field:      field.JSONName,
			Validation: "map",
			Value:      fmt.Sprintf("must be an object (got %s)", FriendlyType(value)),
		}, true
	}
	return xerr.ValidationDetail{}, false
}

// ValidateScalarValue validates one scalar array item using the same type
// vocabulary as schema field declarations.
func ValidateScalarValue(typeName string, value any) error {
	var kind Kind
	switch strings.TrimSpace(typeName) {
	case scalarTypeString:
		kind = KindString
	case "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64",
		"float32", "float64":
		kind = KindNumber
	case "bool":
		kind = KindBool
	case scalarTypeSecret:
		kind = KindSecret
	case scalarTypeDuration, "time.Duration":
		kind = KindDuration
	case "any", "interface{}":
		kind = KindAny
	default:
		return xerr.BadRequest(fmt.Sprintf("schema: unsupported scalar type %q", typeName))
	}
	field := Field{JSONName: "item", Kind: kind}
	if detail, bad := CheckFieldKind(field, value); bad {
		return xerr.Validation("schema array item " + detail.Value)
	}
	return nil
}

// ValidateNestedFields walks schema fields that reference nested schemas and
// validates present values. The caller supplies field metadata and the
// recursive validator so source and generated schema types share the walk.
func ValidateNestedFields[S, F any](
	ctx context.Context,
	schemaName string,
	fields []F,
	values map[string]any,
	applyDefaults bool,
	fieldInfo func(F) (jsonName string, slice bool, nested *S),
	validate func(context.Context, *S, map[string]any, bool) (map[string]any, error),
) error {
	for _, field := range fields {
		jsonName, isSlice, nested := fieldInfo(field)
		if nested == nil {
			continue
		}
		value, present := values[jsonName]
		if !present {
			continue
		}
		if isSlice {
			reflected := reflect.ValueOf(value)
			if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
				continue
			}
			effective := make([]any, reflected.Len())
			for index := range reflected.Len() {
				item, err := validateNestedObject(ctx, schemaName, nested, reflected.Index(index).Interface(), fmt.Sprintf("%s[%d]", jsonName, index), applyDefaults, validate)
				if err != nil {
					return err
				}
				effective[index] = item
			}
			if applyDefaults {
				values[jsonName] = PreserveNestedSliceType(value, effective)
			}
			continue
		}
		if _, isObject := value.(map[string]any); !isObject {
			continue
		}
		item, err := validateNestedObject(ctx, schemaName, nested, value, jsonName, applyDefaults, validate)
		if err != nil {
			return err
		}
		if applyDefaults {
			values[jsonName] = item
		}
	}
	return nil
}

func validateNestedObject[S any](
	ctx context.Context,
	parentName string,
	nested *S,
	value any,
	path string,
	applyDefaults bool,
	validate func(context.Context, *S, map[string]any, bool) (map[string]any, error),
) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: field %q must be an object (got %s)", parentName, path, FriendlyType(value)))
	}
	effective, err := validate(ctx, nested, object, applyDefaults)
	if err != nil {
		return nil, fmt.Errorf("schema %s field %q: %w", parentName, path, err)
	}
	return effective, nil
}

func validateNestedFields(ctx context.Context, schema Schema, values map[string]any, applyDefaults bool) error {
	return ValidateNestedFields(ctx, schema.Name, schema.Fields, values, applyDefaults,
		func(field Field) (string, bool, *Schema) {
			return field.JSONName, field.Slice, field.Nested
		},
		func(ctx context.Context, nested *Schema, object map[string]any, applyDefaults bool) (map[string]any, error) {
			if !applyDefaults {
				return object, ValidateWithoutDefaults(ctx, *nested, object)
			}
			return ApplyDefaultsAndValidate(ctx, *nested, object)
		})
}

// PreserveNestedSliceType keeps the original concrete slice type when nested
// values remain assignable to its element type.
func PreserveNestedSliceType(original any, values []any) any {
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

// FriendlyType names a runtime value in the vocabulary schema diagnostics use.
func FriendlyType(value any) string {
	if value == nil {
		return "null"
	}
	if _, ok := value.(secret.Value); ok {
		return scalarTypeSecret
	}
	kind := reflect.ValueOf(value).Kind()
	if kind == reflect.Slice {
		return "array"
	}
	switch value.(type) {
	case string:
		return scalarTypeString
	case bool:
		return "boolean"
	case time.Duration:
		return scalarTypeDuration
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

// CheckEnumMembership validates string and string-slice enum fields against
// their allowed wire values.
func CheckEnumMembership(field Field, value any) (xerr.ValidationDetail, bool) {
	if len(field.EnumValues) == 0 || value == nil {
		return xerr.ValidationDetail{}, false
	}
	allowed := func(candidate any) (string, bool) {
		text, ok := candidate.(string)
		if !ok {
			return text, false
		}
		return text, slices.Contains(field.EnumValues, text)
	}
	if field.Slice {
		reflected := reflect.ValueOf(value)
		for index := range reflected.Len() {
			candidate := reflected.Index(index).Interface()
			text, ok := allowed(candidate)
			if !ok {
				detail := xerr.ValidationDetail{Field: field.JSONName, Validation: "enum"}
				if _, isString := candidate.(string); !isString {
					detail.Value = fmt.Sprintf("element %d must be an enum string (got %s)", index, FriendlyType(candidate))
				} else {
					detail.Value = fmt.Sprintf("element %d must be one of %v (got %q)", index, field.EnumValues, text)
				}
				return detail, true
			}
		}
		return xerr.ValidationDetail{}, false
	}
	text, ok := allowed(value)
	if ok {
		return xerr.ValidationDetail{}, false
	}
	detail := xerr.ValidationDetail{Field: field.JSONName, Validation: "enum"}
	if _, isString := value.(string); !isString {
		detail.Value = fmt.Sprintf("must be an enum string (got %s)", FriendlyType(value))
	} else {
		detail.Value = fmt.Sprintf("must be one of %v (got %q)", field.EnumValues, text)
	}
	return detail, true
}

func normalizeSecretFields(schema Schema, values map[string]any) error {
	for _, field := range schema.Fields {
		if field.Kind != KindSecret {
			continue
		}
		value, present := values[field.JSONName]
		if !present {
			continue
		}
		if typed, ok := value.(secret.Value); ok {
			values[field.JSONName] = typed
			continue
		}
		text, ok := value.(string)
		if !ok {
			return xerr.Validation(fmt.Sprintf("schema %s field %q must be a secret string", schema.Name, field.JSONName))
		}
		values[field.JSONName] = secret.New(text)
	}
	return nil
}

// DetailsFromVarError rekeys a validator error's details to the schema field.
func DetailsFromVarError(err error, fieldName string) xerr.ValidationDetails {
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

// HasTopLevelValidationTag reports whether the tag contains name before dive.
func HasTopLevelValidationTag(tag, name string) bool {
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
