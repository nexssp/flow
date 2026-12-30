package schema

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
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
	runtimeSchema, err := runtimeSchemaForValidation(schema)
	if err != nil {
		return err
	}
	return schemaruntime.ValidateWithoutDefaults(ctx, runtimeSchema, payload)
}

// ApplyDefaultsAndValidate returns the effective payload after applying
// missing defaults and validating the declared fields. Explicit input values,
// including typed slice values, are preserved.
func ApplyDefaultsAndValidate(ctx context.Context, schema Schema, payload any) (map[string]any, error) {
	runtimeSchema, err := runtimeSchemaForValidation(schema)
	if err != nil {
		return nil, err
	}
	return schemaruntime.ApplyDefaultsAndValidate(ctx, runtimeSchema, payload)
}

// RuntimeSchemaForGenerated lowers the schema subset that can be represented
// without parser or reflection metadata in a generated program: scalar, slice,
// map, pointer, nested-object, enum, and secret fields. Unsupported features
// return an error at the field declaration.
func RuntimeSchemaForGenerated(schema Schema) (schemaruntime.Schema, error) {
	runtimeSchema, unsupportedField, reason, err := schemaRuntimeDescriptor(schema)
	if err != nil {
		return schemaruntime.Schema{}, compiler.SourceError(unsupportedField.Position, "precompiled build cannot lower @schema default for field %q: %v", unsupportedField.Name, err)
	}
	if unsupportedField != nil {
		return schemaruntime.Schema{}, compiler.SourceError(unsupportedField.Position, "precompiled build does not support @schema field %q of type %q: %s", unsupportedField.Name, unsupportedField.Type, reason)
	}
	if field, reason := unsupportedGeneratedSchemaMetadata(schema); field != nil {
		return schemaruntime.Schema{}, compiler.SourceError(field.Position, "precompiled build does not support @schema tag %q on field %q", strings.TrimPrefix(reason, "tag:"), field.Name)
	}
	return runtimeSchema, nil
}

func runtimeSchemaForValidation(schema Schema) (schemaruntime.Schema, error) {
	runtimeSchema, unsupportedField, reason, err := schemaRuntimeDescriptor(schema)
	if err != nil {
		return schemaruntime.Schema{}, err
	}
	if unsupportedField != nil {
		return schemaruntime.Schema{}, xerr.Validation(fmt.Sprintf("schema %s field %q is not supported: %s", schema.Name, unsupportedField.Name, reason))
	}
	return runtimeSchema, nil
}

// RuntimeSchema lowers a source schema for parser-free validation.
func RuntimeSchema(schema Schema) (schemaruntime.Schema, error) {
	return runtimeSchemaForValidation(schema)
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
			Map:        field.Map,
			Pointer:    field.Pointer,
			Nested:     nested,
			EnumValues: slices.Clone(field.EnumValues),
			Required:   field.Required,
			Validate:   field.Tags["validate"],
			HasDefault: hasDefault,
			Default:    defaultValue,
		})
	}
	return runtimeSchema, nil, "", nil
}

func schemaRuntimeKind(field *Field) (schemaruntime.Kind, string, bool) {
	if field.Slice {
		if field.NestedSchema != nil {
			return schemaruntime.KindObject, "", true
		}
		kind, _, supported := schemaRuntimeScalarKind(field)
		if supported {
			return kind, "", true
		}
		return 0, "only non-pointer local nested-schema slices and slices of built-in scalar types are in the generated subset", false
	}
	if field.Map {
		return schemaruntime.KindObject, "", true
	}
	if field.NestedSchema != nil {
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
	case KindSecret:
		return schemaruntime.KindSecret, "", true
	case KindStruct:
		return 0, "struct fields must reference a declared @schema type", false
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

func unsupportedGeneratedSchemaMetadata(schema Schema) (unsupportedField *Field, unsupportedTag string) {
	for index := range schema.Fields {
		field := &schema.Fields[index]
		tags := make([]string, 0, len(field.Tags))
		for tag := range field.Tags {
			tags = append(tags, tag)
		}
		slices.Sort(tags)
		for _, tag := range tags {
			switch tag {
			case "json", "default", "validate", "cli", "usage", "description":
			default:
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

func ValidateScalarValue(typeName string, value any) error {
	return schemaruntime.ValidateScalarValue(typeName, value)
}

func fieldIsRequired(field Field) bool {
	return field.Required || schemaruntime.HasTopLevelValidationTag(field.Tags["validate"], "required")
}
