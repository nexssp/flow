package funcs

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	schemaext "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
	"github.com/nexssp/flow/internal/functionvalue"
	"github.com/nexssp/flow/internal/identifier"
)

type schemaTypeResolver struct {
	schemas    map[string]schemaext.Schema
	runtime    map[string]schemaruntime.Schema
	runtimeErr map[string]error
}

func newSchemaTypeResolver(meta map[string]any) *schemaTypeResolver {
	resolver := &schemaTypeResolver{
		schemas:    make(map[string]schemaext.Schema),
		runtime:    make(map[string]schemaruntime.Schema),
		runtimeErr: make(map[string]error),
	}
	for _, schema := range schemaext.VisibleSchemasFromMeta(meta) {
		resolver.schemas[schema.Name] = schema
		runtimeSchema, err := schemaext.RuntimeSchema(schema)
		if err != nil {
			resolver.runtimeErr[schema.Name] = err
			continue
		}
		resolver.runtime[schema.Name] = runtimeSchema
	}
	return resolver
}

func (resolver *schemaTypeResolver) ResolveFunctionType(name string) (reflect.Type, bool, error) {
	return resolver.resolveType(strings.TrimSpace(name))
}

func (resolver *schemaTypeResolver) HasSchemaTypes() bool {
	return len(resolver.schemas) > 0
}

func (resolver *schemaTypeResolver) resolveType(name string) (reflect.Type, bool, error) {
	if element, ok := strings.CutPrefix(name, "[]"); ok {
		typeOf, found, err := resolver.resolveType(element)
		if err != nil || !found {
			return nil, found, err
		}
		return reflect.SliceOf(typeOf), true, nil
	}
	if element, ok := strings.CutPrefix(name, "map[string]"); ok {
		typeOf, found, err := resolver.resolveType(element)
		if err != nil || !found {
			return nil, found, err
		}
		return reflect.MapOf(reflect.TypeFor[string](), typeOf), true, nil
	}
	schema, exists := resolver.schemas[name]
	if !exists {
		if len(resolver.schemas) == 0 && (identifier.IsValid(name) || identifier.IsQualified(name)) {
			// Some preprocess-time validators (notably @assert) run before the
			// schema directive metadata is visible. Use a structural placeholder
			// so compilation can continue; the final function set is rebuilt
			// once schemas are available.
			return reflect.TypeFor[map[string]any](), true, nil
		}
		return nil, false, nil
	}
	if schemaContainsSecret(schema) {
		return nil, false, fmt.Errorf("secret schema type %q is not allowed in @func signatures", name)
	}
	return schemaext.AnalysisType(schema, make(map[string]bool)), true, nil
}

func (resolver *schemaTypeResolver) CoerceFunctionValue(name string, value any) (any, error) {
	return resolver.coerce(strings.TrimSpace(name), value)
}

func (resolver *schemaTypeResolver) CoerceFunctionParameter(name string, value any) (any, error) {
	target, found, err := resolver.resolveType(strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("unsupported @func type %q", name)
	}
	converted, err := coerceAnalysisValue(value, target)
	if err != nil {
		return nil, err
	}
	return converted.Interface(), nil
}

//nolint:gocyclo // Reflection branches mirror the supported schema type shapes.
func coerceAnalysisValue(value any, target reflect.Type) (reflect.Value, error) {
	if target.Kind() == reflect.Pointer {
		if value == nil {
			return reflect.Zero(target), nil
		}
		element, err := coerceAnalysisValue(value, target.Elem())
		if err != nil {
			return reflect.Value{}, err
		}
		pointer := reflect.New(target.Elem())
		pointer.Elem().Set(element)
		return pointer, nil
	}
	if target.Kind() == reflect.Interface {
		if value == nil {
			return reflect.Zero(target), nil
		}
		return reflect.ValueOf(value), nil
	}
	if target.Kind() == reflect.Slice {
		source := reflect.ValueOf(value)
		if source.Kind() != reflect.Slice && source.Kind() != reflect.Array {
			return reflect.Value{}, fmt.Errorf("got %T, want %s", value, target)
		}
		result := reflect.MakeSlice(target, source.Len(), source.Len())
		for index := range source.Len() {
			element, err := coerceAnalysisValue(source.Index(index).Interface(), target.Elem())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("item %d: %w", index, err)
			}
			result.Index(index).Set(element)
		}
		return result, nil
	}
	if target.Kind() == reflect.Map {
		source := reflect.ValueOf(value)
		if source.Kind() != reflect.Map || source.Type().Key().Kind() != reflect.String {
			return reflect.Value{}, fmt.Errorf("got %T, want %s", value, target)
		}
		result := reflect.MakeMapWithSize(target, source.Len())
		iterator := source.MapRange()
		for iterator.Next() {
			element, err := coerceAnalysisValue(iterator.Value().Interface(), target.Elem())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("key %q: %w", iterator.Key().String(), err)
			}
			key := reflect.New(target.Key()).Elem()
			key.SetString(iterator.Key().String())
			result.SetMapIndex(key, element)
		}
		return result, nil
	}
	if target.Kind() == reflect.Struct {
		object, err := schemaruntime.NormalizeObject(value)
		if err != nil {
			return reflect.Value{}, err
		}
		result := reflect.New(target).Elem()
		for index := range target.NumField() {
			field := target.Field(index)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				name = field.Name
			}
			raw, exists := object[name]
			if !exists {
				continue
			}
			converted, err := coerceAnalysisValue(raw, field.Type)
			if err != nil {
				return reflect.Value{}, fmt.Errorf("field %q: %w", name, err)
			}
			result.Field(index).Set(converted)
		}
		return result, nil
	}
	converted, err := functionvalue.Coerce(value, target)
	if err != nil {
		return reflect.Value{}, err
	}
	if converted == nil {
		return reflect.Zero(target), nil
	}
	return reflect.ValueOf(converted), nil
}

func (resolver *schemaTypeResolver) coerce(name string, value any) (any, error) {
	if element, ok := strings.CutPrefix(name, "[]"); ok {
		source := reflect.ValueOf(value)
		if source.Kind() != reflect.Slice && source.Kind() != reflect.Array {
			return nil, fmt.Errorf("got %T, want []%s", value, element)
		}
		result := make([]any, source.Len())
		for index := range source.Len() {
			converted, err := resolver.coerce(element, source.Index(index).Interface())
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", index, err)
			}
			result[index] = converted
		}
		return result, nil
	}
	if element, ok := strings.CutPrefix(name, "map[string]"); ok {
		source := reflect.ValueOf(value)
		if source.Kind() != reflect.Map || source.Type().Key().Kind() != reflect.String {
			return nil, fmt.Errorf("got %T, want map[string]%s", value, element)
		}
		result := make(map[string]any, source.Len())
		iterator := source.MapRange()
		for iterator.Next() {
			converted, err := resolver.coerce(element, iterator.Value().Interface())
			if err != nil {
				return nil, fmt.Errorf("key %q: %w", iterator.Key().String(), err)
			}
			result[iterator.Key().String()] = converted
		}
		return result, nil
	}
	if _, exists := resolver.schemas[name]; !exists {
		return nil, fmt.Errorf("unsupported @func schema type %q", name)
	}
	if runtimeErr := resolver.runtimeErr[name]; runtimeErr != nil {
		return nil, runtimeErr
	}
	object, err := schemaruntime.NormalizeObject(value)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	if err := schemaruntime.ValidateWithoutDefaults(context.Background(), resolver.runtime[name], object); err != nil {
		return nil, err
	}
	return object, nil
}

func schemaContainsSecret(schema schemaext.Schema) bool {
	for index := range schema.Fields {
		field := &schema.Fields[index]
		if field.Kind == schemaext.KindSecret {
			return true
		}
		if field.NestedSchema != nil && schemaContainsSecret(*field.NestedSchema) {
			return true
		}
	}
	return false
}
