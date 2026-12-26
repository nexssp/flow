package schema

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/validation"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

const (
	typeString   = "string"
	typeNumber   = "number"
	typeObject   = "object"
	typeDuration = "duration"
)

type Kind uint8

const (
	KindString Kind = iota
	KindInt
	KindFloat
	KindBool
	KindDuration
	KindAny
	KindStruct
	KindSecret
)

type Field struct {
	Name            string
	JSONName        string
	Type            string
	Kind            Kind
	Required        bool
	ElemType        string
	Pointer         bool
	Slice           bool
	Map             bool
	Tags            map[string]string
	Embed           string
	EnumType        string
	EnumValues      []string
	TypedDefault    any
	HasTypedDefault bool
	NestedSchema    *Schema `json:"-"`
	Position        compiler.Position
}

type Schema struct {
	Name   string
	Fields []Field
}

const inheritedSchemasMetaKey = "schema.inherited"

func SchemasFromMap(meta map[string]any) []Schema {
	schemas, _ := meta["schemas"].([]Schema)
	return schemas
}

// VisibleSchemasFromMeta returns local schemas plus schemas from explicitly
// included modules, qualified by each include alias. It does not merge imported
// schemas into the local declaration set; callers must use the qualified name
// (for example, memory.ChatTurn) to select an imported schema.
func VisibleSchemasFromMeta(meta map[string]any) []Schema {
	return visibleSchemas(meta, make(map[*compiler.PreparedSource][]Schema))
}

func visibleSchemas(meta map[string]any, cache map[*compiler.PreparedSource][]Schema) []Schema {
	visible := append([]Schema(nil), SchemasFromMap(meta)...)
	for _, imported := range compiler.SourceImports(meta) {
		if imported.Source == nil {
			continue
		}
		child, ok := cache[imported.Source]
		if !ok {
			child = visibleSchemas(imported.Source.MetadataReadOnly(), cache)
			cache[imported.Source] = child
		}
		for _, target := range child {
			target.Name = imported.Namespace + "." + target.Name
			visible = append(visible, target)
		}
	}
	seen := make(map[string]struct{}, len(visible))
	for _, schema := range visible {
		seen[schema.Name] = struct{}{}
	}
	if inherited, ok := meta[inheritedSchemasMetaKey].([]Schema); ok {
		for _, schema := range inherited {
			if _, exists := seen[schema.Name]; exists {
				continue
			}
			seen[schema.Name] = struct{}{}
			visible = append(visible, schema)
		}
	}
	return visible
}

func inheritVisibleSchemas(parentMeta, childMeta map[string]any) error {
	if childMeta == nil {
		return nil
	}
	visible := VisibleSchemasFromMeta(parentMeta)
	if len(visible) == 0 {
		return nil
	}
	inherited, _ := childMeta[inheritedSchemasMetaKey].([]Schema)
	seen := make(map[string]struct{}, len(inherited)+len(visible))
	for _, schema := range inherited {
		seen[schema.Name] = struct{}{}
	}
	for _, schema := range visible {
		if _, exists := seen[schema.Name]; exists {
			continue
		}
		seen[schema.Name] = struct{}{}
		// Schema declarations are immutable after preprocessing. Keep the
		// shared field slice instead of copying every field/tag/enum for every
		// nested pipeline scope; large include graphs otherwise retain GBs of
		// duplicate schema metadata.
		inherited = append(inherited, schema)
	}
	if len(inherited) > 0 {
		childMeta[inheritedSchemasMetaKey] = inherited
	}
	return nil
}

func SplitFields(s Schema) (payload, config []string) {
	payload = make([]string, 0, len(s.Fields))
	config = make([]string, 0, len(s.Fields))

	for i := range s.Fields {
		f := s.Fields[i]
		toConfig := f.Tags["config"] == "true"
		toPayload := f.Tags["payload"] == "true" || !toConfig

		if toPayload {
			payload = append(payload, f.JSONName)
		}
		if toConfig {
			config = append(config, f.JSONName)
		}
	}
	return payload, config
}

func ByName(meta map[string]any, name string) (Schema, bool) {
	for _, s := range VisibleSchemasFromMeta(meta) {
		if s.Name == name {
			return s, true
		}
	}
	return Schema{}, false
}

// Validate applies missing defaults and checks payload against the declared schema.
//
// For every field that is present, the check proceeds in two stages:
//
//  1. Go-kind check (checkFieldKind): the payload value's kind must
//     match the schema field's declared type.
//  2. Tag check (validation.Var): when the field carries a
//     `validate:"..."` tag, the value is validated against the tag
//     expression using the same validator/v10 instance that powers
//     validation.Struct.
//
// A trailing `!` on a field name requires the key to be present. A root-level
// validate:"required" rule is also honored for compatibility and retains the
// validator's non-zero-value semantics.
//
// ctx is threaded from the caller so context-aware custom rules
// registered via validation.RegisterCustom see the live context, and
// so a canceled invocation aborts validation promptly.
func Validate(ctx context.Context, schema Schema, payload any) error {
	_, err := ApplyDefaultsAndValidate(ctx, schema, payload)
	return err
}

// ValidateWithoutDefaults checks a payload against a schema without adding
// default values or changing the payload. Unknown fields are left untouched.
func ValidateWithoutDefaults(ctx context.Context, schema Schema, payload any) error {
	values, ok := payload.(map[string]any)
	if !ok {
		return xerr.Validation(fmt.Sprintf("schema %s: expected object, got %T", schema.Name, payload))
	}
	if err := validateValues(ctx, schema, values); err != nil {
		return err
	}
	return validateNestedFields(ctx, schema, values, false)
}

// ApplyDefaultsAndValidate returns the effective payload after applying
// missing defaults and validating the declared fields. Explicit input values,
// including typed slice values, are preserved.
func ApplyDefaultsAndValidate(ctx context.Context, schema Schema, payload any) (map[string]any, error) {
	if runtimeSchema, supported := runtimeSchemaForSource(schema); supported {
		return schemaruntime.ApplyDefaultsAndValidate(ctx, runtimeSchema, payload)
	}
	m, err := ApplyDefaults(schema, payload)
	if err != nil {
		return nil, err
	}
	if err := validateNestedFields(ctx, schema, m, true); err != nil {
		return nil, err
	}
	if err := normalizeSecretFields(schema, m); err != nil {
		return nil, err
	}
	if err := validateValues(ctx, schema, m); err != nil {
		return nil, err
	}
	return m, nil
}

// RuntimeSchemaForGenerated lowers only the scalar schema subset that can be
// represented exactly without parser or reflection metadata in a generated
// program. Unsupported features return an error at the field declaration.
func RuntimeSchemaForGenerated(schema Schema) (schemaruntime.Schema, error) {
	runtimeSchema, unsupportedField, reason, err := schemaRuntimeDescriptor(schema)
	if err != nil {
		return schemaruntime.Schema{}, compiler.SourceError(unsupportedField.Position, "precompiled build cannot lower @schema default for field %q: %v", unsupportedField.Name, err)
	}
	if unsupportedField != nil {
		return schemaruntime.Schema{}, compiler.SourceError(unsupportedField.Position, "precompiled build does not support @schema field %q of type %q: %s", unsupportedField.Name, unsupportedField.Type, reason)
	}
	if field, reason := unsupportedGeneratedSchemaMetadata(schema); field != nil {
		if reason == "typed-default" {
			return schemaruntime.Schema{}, compiler.SourceError(field.Position, "precompiled build does not support typed @schema defaults for field %q", field.Name)
		}
		return schemaruntime.Schema{}, compiler.SourceError(field.Position, "precompiled build does not support @schema tag %q on field %q", strings.TrimPrefix(reason, "tag:"), field.Name)
	}
	return runtimeSchema, nil
}

func runtimeSchemaForSource(schema Schema) (schemaruntime.Schema, bool) {
	runtimeSchema, unsupportedField, _, err := schemaRuntimeDescriptor(schema)
	return runtimeSchema, unsupportedField == nil && err == nil
}

func schemaRuntimeDescriptor(schema Schema) (runtimeSchema schemaruntime.Schema, unsupportedField *Field, reason string, err error) {
	runtimeSchema = schemaruntime.Schema{Name: schema.Name, Fields: make([]schemaruntime.Field, 0, len(schema.Fields))}
	for index := range schema.Fields {
		field := &schema.Fields[index]
		kind, reason, supported := schemaRuntimeKind(field)
		if !supported {
			return schemaruntime.Schema{}, field, reason, nil
		}
		var nested *schemaruntime.Schema
		if field.NestedSchema != nil {
			nestedSchema, unsupported, nestedReason, nestedErr := schemaRuntimeDescriptor(*field.NestedSchema)
			if nestedErr != nil {
				return schemaruntime.Schema{}, unsupported, nestedReason, nestedErr
			}
			if unsupported != nil {
				return schemaruntime.Schema{}, unsupported, nestedReason, nil
			}
			nested = &nestedSchema
		}
		defaultValue, hasDefault, err := fieldDefaultValue(*field)
		if err != nil {
			return schemaruntime.Schema{}, field, "", err
		}
		runtimeSchema.Fields = append(runtimeSchema.Fields, schemaruntime.Field{
			Name:       field.Name,
			JSONName:   field.JSONName,
			Kind:       kind,
			Slice:      field.Slice,
			Nested:     nested,
			Required:   field.Required,
			Validate:   field.Tags["validate"],
			HasDefault: hasDefault,
			Default:    defaultValue,
		})
	}
	return runtimeSchema, nil, "", nil
}

func schemaRuntimeKind(field *Field) (schemaruntime.Kind, string, bool) {
	if field.Pointer || field.Map || field.Embed != "" || field.EnumType != "" || len(field.EnumValues) > 0 {
		return 0, "pointers, collections, maps, embedded fields, and enums are not in the generated subset", false
	}
	if field.Slice {
		if hasPointerSliceElement(field.Type) {
			return 0, "pointer-element slices are not in the generated subset", false
		}
		if field.NestedSchema != nil {
			if hasQualifiedNestedSchemaType(field) {
				return 0, "cross-module nested schema references are not in the generated subset", false
			}
			return schemaruntime.KindObject, "", true
		}
		kind, _, supported := schemaRuntimeScalarKind(field)
		if supported {
			return kind, "", true
		}
		return 0, "only non-pointer local nested-schema slices and slices of built-in scalar types are in the generated subset", false
	}
	if field.NestedSchema != nil {
		if hasQualifiedNestedSchemaType(field) {
			return 0, "cross-module nested schema references are not in the generated subset", false
		}
		return schemaruntime.KindObject, "", true
	}
	return schemaRuntimeScalarKind(field)
}

func schemaRuntimeScalarKind(field *Field) (schemaruntime.Kind, string, bool) {
	switch field.Kind {
	case KindString:
		return schemaruntime.KindString, "", true
	case KindInt, KindFloat:
		return schemaruntime.KindNumber, "", true
	case KindBool:
		return schemaruntime.KindBool, "", true
	case KindDuration:
		return schemaruntime.KindDuration, "", true
	case KindStruct, KindSecret:
		return 0, "struct and secret fields are not in the generated subset", false
	case KindAny:
		typeName := field.Type
		if field.Slice {
			typeName = field.ElemType
		}
		if typeName == "any" || typeName == "interface{}" {
			return schemaruntime.KindAny, "", true
		}
	}
	return 0, "only built-in string, integer, float, bool, duration, any, and interface{} fields are supported", false
}

func hasPointerSliceElement(typeName string) bool {
	typeName = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(typeName), "*"))
	if !strings.HasPrefix(typeName, "[]") {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(typeName[2:]), "*")
}

func hasQualifiedNestedSchemaType(field *Field) bool {
	for _, typeName := range []string{field.ElemType, field.Type} {
		typeName = strings.TrimSpace(typeName)
		typeName = strings.TrimPrefix(typeName, "[]")
		typeName = strings.TrimPrefix(typeName, "*")
		if strings.Contains(typeName, ".") {
			return true
		}
	}
	return false
}

func unsupportedGeneratedSchemaMetadata(schema Schema) (unsupportedField *Field, unsupportedTag string) {
	for index := range schema.Fields {
		field := &schema.Fields[index]
		if field.HasTypedDefault {
			return field, "typed-default"
		}
		tags := make([]string, 0, len(field.Tags))
		for tag := range field.Tags {
			tags = append(tags, tag)
		}
		slices.Sort(tags)
		for _, tag := range tags {
			if tag != "json" && tag != "default" && tag != "validate" {
				return field, "tag:" + tag
			}
		}
		if field.NestedSchema != nil {
			if nested, reason := unsupportedGeneratedSchemaMetadata(*field.NestedSchema); nested != nil {
				return nested, reason
			}
		}
	}
	return nil, ""
}

// validateNestedFields recursively checks fields whose type names an earlier
// @schema declaration. In defaulting mode it replaces nested values with their
// effective maps so nested defaults are visible to downstream actions.
func validateNestedFields(ctx context.Context, schema Schema, values map[string]any, applyDefaults bool) error {
	for index := range schema.Fields {
		field := &schema.Fields[index]
		if field.NestedSchema == nil {
			continue
		}
		value, present := values[field.JSONName]
		if !present {
			continue
		}
		if field.Slice {
			items, ok := sliceValue(value)
			if !ok {
				continue // The field-kind check reports the container mismatch.
			}
			effective := make([]any, len(items))
			for index, item := range items {
				object, err := nestedObject(ctx, schema, field, item, fmt.Sprintf("%s[%d]", field.JSONName, index), applyDefaults)
				if err != nil {
					return err
				}
				effective[index] = object
			}
			if applyDefaults {
				values[field.JSONName] = preserveNestedSliceType(value, effective)
			}
			continue
		}
		object, isObject := value.(map[string]any)
		if !isObject {
			continue // The field-kind check reports the object mismatch.
		}
		effective, err := nestedObject(ctx, schema, field, object, field.JSONName, applyDefaults)
		if err != nil {
			return err
		}
		if applyDefaults {
			values[field.JSONName] = effective
		}
	}
	return nil
}

func nestedObject(ctx context.Context, parent Schema, field *Field, value any, path string, applyDefaults bool) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: field %q must be an object (got %s)", parent.Name, path, friendlyType(value)))
	}
	var (
		effective map[string]any
		err       error
	)
	if applyDefaults {
		effective, err = ApplyDefaultsAndValidate(ctx, *field.NestedSchema, object)
	} else {
		err = ValidateWithoutDefaults(ctx, *field.NestedSchema, object)
		effective = object
	}
	if err != nil {
		return nil, fmt.Errorf("schema %s field %q: %w", parent.Name, path, err)
	}
	return effective, nil
}

func sliceValue(value any) ([]any, bool) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
		return nil, false
	}
	items := make([]any, reflected.Len())
	for index := range reflected.Len() {
		items[index] = reflected.Index(index).Interface()
	}
	return items, true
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

func validateValues(ctx context.Context, schema Schema, m map[string]any) error {
	var details xerr.ValidationDetails
	for i := range schema.Fields {
		field := schema.Fields[i]
		value, present := m[field.JSONName]
		rule := field.Tags["validate"]
		required := fieldIsRequired(field)
		legacyRequired := hasTopLevelValidationTag(rule, "required")

		if !present {
			if required {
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
		if detail, bad := checkEnumMembership(field, value); bad {
			details = append(details, detail)
			continue
		}
		if field.Kind == KindSecret {
			secretValue, _ := value.(secret.Value)
			if legacyRequired && secret.IsEmpty(secretValue) {
				details = append(details, xerr.ValidationDetail{Field: field.JSONName, Validation: "required", Value: "is required"})
			}
			continue
		}

		if rule == "" {
			continue
		}
		// Bare "required" is already satisfied by presence above; every
		// other tag (including "required,email", "oneof=…", "gt=0", and
		// the plain "email", "min=3", … forms) goes through the
		// validator.
		if err := validation.Var(ctx, value, rule); err != nil {
			details = append(details, detailsFromVarError(err, field.JSONName)...)
		}
	}

	if len(details) > 0 {
		var b strings.Builder
		b.WriteString("schema ")
		b.WriteString(schema.Name)
		b.WriteString(" failed:")
		for _, d := range details {
			b.WriteString("\n    • field ")
			fmt.Fprintf(&b, "%q", d.Field)
			b.WriteByte(' ')
			if d.Value != "" {
				b.WriteString(d.Value)
			} else {
				b.WriteString("failed ")
				b.WriteString(d.Validation)
				b.WriteString(" check")
			}
		}
		return &xerr.AppError{
			Kind:              xerr.KindValidation,
			Message:           b.String(),
			ValidationDetails: details,
		}
	}
	return nil
}

func normalizeSecretFields(schema Schema, values map[string]any) error {
	for index := range schema.Fields {
		field := &schema.Fields[index]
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

// detailsFromVarError unwraps a *xerr.AppError produced by
// validation.Var and rekeys each ValidationDetail with the JSON field
// name schema.Validate was checking. Var operates on a single scalar,
// so its details carry an empty Field.
func detailsFromVarError(err error, fieldName string) xerr.ValidationDetails {
	if appErr, ok := errors.AsType[*xerr.AppError](err); ok && len(appErr.ValidationDetails) > 0 {
		out := make(xerr.ValidationDetails, 0, len(appErr.ValidationDetails))
		for _, d := range appErr.ValidationDetails {
			if d.Field == "" {
				d.Field = fieldName
			}
			out = append(out, d)
		}
		return out
	}
	return xerr.ValidationDetails{{
		Field:      fieldName,
		Validation: "custom",
		Value:      err.Error(),
	}}
}

func checkEnumMembership(field Field, value any) (xerr.ValidationDetail, bool) {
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
					detail.Value = fmt.Sprintf("element %d must be an enum string (got %s)", index, friendlyType(candidate))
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
		detail.Value = fmt.Sprintf("must be an enum string (got %s)", friendlyType(value))
	} else {
		detail.Value = fmt.Sprintf("must be one of %v (got %q)", field.EnumValues, text)
	}
	return detail, true
}

// checkFieldKind compares the runtime kind of value against the
// schema field's declared Go kind. Each mismatch produces a
// ValidationDetail whose Value reads "must be X (got Y)".
func ValidateScalarValue(typeName string, value any) error {
	if !IsScalarTypeName(typeName) {
		return xerr.BadRequest(fmt.Sprintf("schema: unsupported scalar type %q", typeName))
	}
	field := Field{Type: typeName, JSONName: "item"}
	classifyFieldType(&field)
	if detail, bad := checkFieldKind(field, value); bad {
		return xerr.Validation("schema array item " + detail.Value)
	}
	return nil
}

//nolint:gocyclo // The validator reports a distinct typed diagnostic for each supported schema kind.
func checkFieldKind(field Field, value any) (xerr.ValidationDetail, bool) {
	if field.Pointer && value == nil {
		return xerr.ValidationDetail{}, false
	}
	detail := xerr.ValidationDetail{Field: field.JSONName}

	switch {
	case field.Slice:
		// Preserve the caller's concrete slice type. Element constraints are
		// handled by validation tags such as `dive,required` below.
		reflected := reflect.ValueOf(value)
		if !reflected.IsValid() || reflected.Kind() != reflect.Slice {
			detail.Validation = "slice"
			detail.Value = fmt.Sprintf("must be an array (got %s)", friendlyType(value))
			return detail, true
		}
		return detail, false
	case field.Map:
		if _, ok := value.(map[string]any); !ok {
			detail.Validation = "map"
			detail.Value = fmt.Sprintf("must be an object (got %s)", friendlyType(value))
			return detail, true
		}
		return detail, false
	}

	switch field.Kind {
	case KindString:
		if _, ok := value.(string); !ok {
			detail.Validation = typeString
			detail.Value = fmt.Sprintf("must be a string (got %s)", friendlyType(value))
			return detail, true
		}
	case KindInt, KindFloat:
		switch value.(type) {
		case int, int8, int16, int32, int64,
			uint, uint8, uint16, uint32, uint64,
			float32, float64:
		default:
			detail.Validation = typeNumber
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
			detail.Validation = typeDuration
			detail.Value = fmt.Sprintf("must be a duration (got %s)", friendlyType(value))
			return detail, true
		}
	case KindSecret:
		if _, ok := value.(secret.Value); !ok {
			detail.Validation = "secret"
			detail.Value = fmt.Sprintf("must be a secret value (got %s)", friendlyType(value))
			return detail, true
		}
	case KindStruct:
		if _, ok := value.(map[string]any); !ok {
			detail.Validation = typeObject
			detail.Value = fmt.Sprintf("must be an object (got %s)", friendlyType(value))
			return detail, true
		}
	case KindAny:
	}

	return detail, false
}

// friendlyType names a runtime value in vocabulary the schema uses:
// "string", typeNumber, "boolean", "array", typeObject, "null". Anything
// unrecognized falls back to Go's %T.
func friendlyType(v any) string {
	if v == nil {
		return "null"
	}
	if reflect.ValueOf(v).Kind() == reflect.Slice {
		return "array"
	}
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case time.Duration:
		return typeDuration
	case secret.Value:
		return "secret"
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return typeNumber
	case map[string]any:
		return typeObject
	default:
		return fmt.Sprintf("%T", v)
	}
}

func fieldIsRequired(field Field) bool {
	return field.Required || hasTopLevelValidationTag(field.Tags["validate"], "required")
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
