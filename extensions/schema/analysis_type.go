package schema

import (
	"reflect"
	"strconv"
	"strings"

	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

// AnalysisType builds the static proxy struct used by typed expression
// analysis for a schema. Both pipeline and @func signatures share this shape.
func AnalysisType(schema Schema, visiting map[string]bool) reflect.Type {
	if visiting[schema.Name] {
		return reflect.TypeFor[any]()
	}
	visiting[schema.Name] = true
	defer delete(visiting, schema.Name)

	fields := make([]reflect.StructField, 0, len(schema.Fields))
	for index := range schema.Fields {
		field := &schema.Fields[index]
		if field.JSONName == "-" {
			continue
		}
		jsonName := field.JSONName
		if jsonName == "" && field.Name != "" {
			jsonName = strings.ToLower(field.Name[:1]) + field.Name[1:]
		}
		if jsonName == "" {
			continue
		}
		fields = append(fields, reflect.StructField{
			Name: AnalysisFieldName(len(fields)),
			Type: FieldAnalysisType(*field, visiting),
			Tag: reflect.StructTag(
				"expr:" + strconv.Quote(jsonName) +
					" json:" + strconv.Quote(jsonName) +
					" flow_input_schema:\"true\"",
			),
		})
	}
	if len(fields) == 0 {
		return reflect.TypeFor[struct{}]()
	}
	return reflect.StructOf(fields)
}

// FieldAnalysisType returns the expression-analysis type for one schema field.
func FieldAnalysisType(field Field, visiting map[string]bool) reflect.Type {
	var fieldType reflect.Type
	switch {
	case field.Map:
		keyType := schemaMapKeyAnalysisType(field.Type)
		elementType := schemaElementAnalysisType(field, visiting)
		fieldType = reflect.MapOf(keyType, elementType)
	case field.Slice:
		fieldType = reflect.SliceOf(schemaElementAnalysisType(field, visiting))
	default:
		fieldType = schemaElementAnalysisType(field, visiting)
	}
	if field.Pointer {
		fieldType = reflect.PointerTo(fieldType)
	}
	return fieldType
}

func schemaElementAnalysisType(field Field, visiting map[string]bool) reflect.Type {
	if field.NestedSchema != nil {
		return AnalysisType(*field.NestedSchema, visiting)
	}
	if field.EnumType != "" {
		return reflect.TypeFor[string]()
	}
	if field.Slice || field.Map {
		return NamedAnalysisType(field.ElemType)
	}
	typeName := strings.TrimSpace(strings.TrimPrefix(field.Type, "*"))
	return NamedAnalysisType(typeName)
}

func schemaMapKeyAnalysisType(typeName string) reflect.Type {
	typeName = strings.TrimPrefix(strings.TrimSpace(typeName), "*")
	if !strings.HasPrefix(typeName, "map[") {
		return reflect.TypeFor[string]()
	}
	keyName, _, ok := strings.Cut(strings.TrimPrefix(typeName, "map["), "]")
	if !ok {
		return reflect.TypeFor[string]()
	}
	keyType := NamedAnalysisType(strings.TrimSpace(keyName))
	if keyType == reflect.TypeFor[any]() || !keyType.Comparable() {
		return reflect.TypeFor[string]()
	}
	return keyType
}

// NamedAnalysisType returns the analysis type for a schema scalar type name.
func NamedAnalysisType(typeName string) reflect.Type {
	if typ, ok := schemaruntime.ScalarType(typeName); ok {
		return typ
	}
	return reflect.TypeFor[any]()
}

// AnalysisFieldName is the synthetic Go field name used by analysis proxies.
func AnalysisFieldName(index int) string {
	return "Field" + strconv.Itoa(index)
}
