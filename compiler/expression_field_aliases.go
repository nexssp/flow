package compiler

import (
	"reflect"
	"strings"
)

// ExpressionField describes one exported struct field visible to Flow
// expressions, including promoted fields from embedded structs.
type ExpressionField struct {
	Name            string
	SnakeName       string
	ExpressionName  string
	ExpressionSnake string
	JSONName        string
	Type            reflect.Type
	Tag             reflect.StructTag
	Index           []int
}

// PrimaryAliases returns the direct aliases (Go name, expr tag, JSON name) in
// the precedence order expression views use.
func (f ExpressionField) PrimaryAliases() []string {
	return nonEmptyAliases(f.Name, f.ExpressionName, f.JSONName)
}

// SnakeAliases returns the snake_case fallback aliases in the precedence order
// expression views use.
func (f ExpressionField) SnakeAliases() []string {
	return nonEmptyAliases(f.SnakeName, f.ExpressionSnake)
}

func nonEmptyAliases(values ...string) []string {
	aliases := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			aliases = append(aliases, value)
		}
	}
	return aliases
}

// ExpressionStructFields returns exported fields in Go's normal direct-field
// order, with ambiguous embedded names excluded and outer fields shadowing
// embedded fields of the same Go name.
func ExpressionStructFields(valueType reflect.Type) []ExpressionField {
	for valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType.Kind() != reflect.Struct {
		return nil
	}
	type fieldSource struct {
		typeOf reflect.Type
		prefix []int
		path   map[reflect.Type]bool
	}
	var fields []ExpressionField
	seenNames := make(map[string]bool)
	layer := []fieldSource{{typeOf: valueType, path: make(map[reflect.Type]bool)}}
	for len(layer) > 0 {
		candidates := make(map[string][]ExpressionField)
		var next []fieldSource
		for _, source := range layer {
			if source.path[source.typeOf] {
				continue
			}
			path := make(map[reflect.Type]bool, len(source.path)+1)
			for seen := range source.path {
				path[seen] = true
			}
			path[source.typeOf] = true
			for field := range source.typeOf.Fields() {
				index := append(append([]int(nil), source.prefix...), field.Index...)
				if field.IsExported() {
					expressionName := field.Tag.Get("expr")
					jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
					if jsonName == "-" {
						jsonName = ""
					}
					candidates[field.Name] = append(candidates[field.Name], ExpressionField{
						Name: field.Name, SnakeName: SnakeCase(field.Name),
						ExpressionName: expressionName, ExpressionSnake: SnakeCase(expressionName),
						JSONName: jsonName, Type: field.Type, Tag: field.Tag, Index: index,
					})
				}
				if !field.Anonymous {
					continue
				}
				embedded := field.Type
				for embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if embedded.Kind() == reflect.Struct {
					next = append(next, fieldSource{typeOf: embedded, prefix: index, path: path})
				}
			}
		}
		for _, source := range layer {
			for field := range source.typeOf.Fields() {
				name := field.Name
				matches := candidates[name]
				if seenNames[name] || len(matches) == 0 {
					continue
				}
				seenNames[name] = true
				if len(matches) == 1 {
					fields = append(fields, matches[0])
				}
			}
		}
		layer = next
	}
	return fields
}

// ExpressionFieldValue reads one field selected by ExpressionField.Index,
// following pointers and interfaces through promoted fields.
func ExpressionFieldValue(root reflect.Value, index []int) (reflect.Value, bool) {
	value := root
	for _, part := range index {
		for value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface {
			if value.IsNil() {
				return reflect.Value{}, false
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		value = value.Field(part)
	}
	return value, true
}

// ExpressionStructField resolves a member name against the same aliases and
// precedence as an expression view.
func ExpressionStructField(value reflect.Value, name string) reflect.Value {
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return reflect.Value{}
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	fields := ExpressionStructFields(value.Type())
	for _, aliases := range []func(ExpressionField) []string{
		ExpressionField.PrimaryAliases,
		ExpressionField.SnakeAliases,
	} {
		for index := range fields {
			for _, alias := range aliases(fields[index]) {
				if alias != name {
					continue
				}
				fieldValue, ok := ExpressionFieldValue(value, fields[index].Index)
				if ok && fieldValue.CanInterface() {
					return fieldValue
				}
			}
		}
	}
	return reflect.Value{}
}
