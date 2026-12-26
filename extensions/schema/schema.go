package schema

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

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
	if runtimeSchema, supported := runtimeSchemaForSource(schema); supported {
		return schemaruntime.ValidateWithoutDefaults(ctx, runtimeSchema, payload)
	}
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
	return schemaruntime.ValidateNestedFields(ctx, schema.Name, schema.Fields, values, applyDefaults,
		func(field Field) (string, bool, *Schema) {
			return field.JSONName, field.Slice, field.NestedSchema
		},
		func(ctx context.Context, nested *Schema, object map[string]any, applyDefaults bool) (map[string]any, error) {
			if !applyDefaults {
				return object, ValidateWithoutDefaults(ctx, *nested, object)
			}
			return ApplyDefaultsAndValidate(ctx, *nested, object)
		})
}

func validateValues(ctx context.Context, schema Schema, m map[string]any) error {
	var details xerr.ValidationDetails
	for i := range schema.Fields {
		field := schema.Fields[i]
		value, present := m[field.JSONName]
		rule := field.Tags["validate"]
		required := fieldIsRequired(field)
		legacyRequired := schemaruntime.HasTopLevelValidationTag(rule, "required")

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
			details = append(details, schemaruntime.DetailsFromVarError(err, field.JSONName)...)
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
	if field.Slice {
		return schemaruntime.CheckFieldKind(schemaruntime.Field{JSONName: field.JSONName, Slice: true, Kind: schemaruntime.KindAny}, value)
	}
	if field.Map {
		if _, ok := value.(map[string]any); !ok {
			return xerr.ValidationDetail{Field: field.JSONName, Validation: "map", Value: fmt.Sprintf("must be an object (got %s)", friendlyType(value))}, true
		}
		return xerr.ValidationDetail{Field: field.JSONName}, false
	}
	if field.Kind == KindSecret {
		if _, ok := value.(secret.Value); !ok {
			return xerr.ValidationDetail{Field: field.JSONName, Validation: "secret", Value: fmt.Sprintf("must be a secret value (got %s)", friendlyType(value))}, true
		}
		return xerr.ValidationDetail{Field: field.JSONName}, false
	}
	runtimeField := schemaruntime.Field{JSONName: field.JSONName}
	switch field.Kind {
	case KindString:
		runtimeField.Kind = schemaruntime.KindString
	case KindInt, KindFloat:
		runtimeField.Kind = schemaruntime.KindNumber
	case KindBool:
		runtimeField.Kind = schemaruntime.KindBool
	case KindDuration:
		runtimeField.Kind = schemaruntime.KindDuration
	case KindStruct:
		runtimeField.Kind = schemaruntime.KindObject
	case KindAny:
		runtimeField.Kind = schemaruntime.KindAny
	case KindSecret:
		runtimeField.Kind = schemaruntime.KindAny
	}
	return schemaruntime.CheckFieldKind(runtimeField, value)
}

// friendlyType names a runtime value in vocabulary the schema uses:
// "string", typeNumber, "boolean", "array", typeObject, "null". Anything
// unrecognized falls back to Go's %T.
func friendlyType(v any) string {
	if _, ok := v.(secret.Value); ok {
		return "secret"
	}
	return schemaruntime.FriendlyType(v)
}

func fieldIsRequired(field Field) bool {
	return field.Required || schemaruntime.HasTopLevelValidationTag(field.Tags["validate"], "required")
}
