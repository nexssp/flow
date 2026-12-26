// Package functionvalue owns the @func type grammar and runtime coercion shared
// by the source projection evaluator and generated precompiled projections.
package functionvalue

import (
	"fmt"
	"math"
	"reflect"
	"strings"
)

// Type resolves a supported @func parameter or result type.
// It accepts the scalar types plus any, recursively nested []T and map[string]T.
func Type(name string) (reflect.Type, bool) {
	name = strings.TrimSpace(name)
	switch name {
	case "int":
		return reflect.TypeFor[int](), true
	case "int64":
		return reflect.TypeFor[int64](), true
	case "float64":
		return reflect.TypeFor[float64](), true
	case "string":
		return reflect.TypeFor[string](), true
	case "bool":
		return reflect.TypeFor[bool](), true
	case "any":
		return reflect.TypeFor[any](), true
	}
	if element, ok := strings.CutPrefix(name, "[]"); ok {
		elementType, valid := Type(element)
		if !valid {
			return nil, false
		}
		return reflect.SliceOf(elementType), true
	}
	if value, ok := strings.CutPrefix(name, "map[string]"); ok {
		valueType, valid := Type(value)
		if !valid {
			return nil, false
		}
		return reflect.MapOf(reflect.TypeFor[string](), valueType), true
	}
	return nil, false
}

// Coerce converts a dynamic @func argument or result to target using Flow's
// collection and numeric coercion rules.
func Coerce(value any, target reflect.Type) (any, error) {
	if target.Kind() == reflect.Interface && target.NumMethod() == 0 {
		return value, nil
	}
	if value == nil {
		return nil, fmt.Errorf("cannot use null as %s", target)
	}
	source := reflect.ValueOf(value)
	if source.Type().AssignableTo(target) {
		return value, nil
	}
	if target.Kind() == reflect.Slice {
		return coerceSlice(source, target)
	}
	if target.Kind() == reflect.Map {
		return coerceMap(source, target)
	}
	return coerceScalar(value, source, target)
}

func coerceSlice(source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() != reflect.Slice && source.Kind() != reflect.Array {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	result := reflect.MakeSlice(target, source.Len(), source.Len())
	for index := range source.Len() {
		converted, err := Coerce(source.Index(index).Interface(), target.Elem())
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", index, err)
		}
		if converted == nil {
			result.Index(index).SetZero()
			continue
		}
		result.Index(index).Set(reflect.ValueOf(converted))
	}
	return result.Interface(), nil
}

func coerceMap(source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() != reflect.Map {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	result := reflect.MakeMapWithSize(target, source.Len())
	iterator := source.MapRange()
	for iterator.Next() {
		key, err := coerceMapKey(iterator.Key(), target.Key())
		if err != nil {
			return nil, err
		}
		converted, err := Coerce(iterator.Value().Interface(), target.Elem())
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", key.String(), err)
		}
		if converted == nil {
			result.SetMapIndex(key, reflect.Zero(target.Elem()))
			continue
		}
		result.SetMapIndex(key, reflect.ValueOf(converted))
	}
	return result.Interface(), nil
}

func coerceMapKey(key reflect.Value, target reflect.Type) (reflect.Value, error) {
	if key.Kind() == reflect.Interface {
		if key.IsNil() {
			return reflect.Value{}, fmt.Errorf("map key is null, want %s", target)
		}
		key = key.Elem()
	}
	if key.Kind() == reflect.String && target.Kind() == reflect.String {
		return key.Convert(target), nil
	}
	if !key.Type().AssignableTo(target) {
		return reflect.Value{}, fmt.Errorf("got map key type %s, want %s", key.Type(), target)
	}
	return key, nil
}

func coerceScalar(value any, source reflect.Value, target reflect.Type) (any, error) {
	if !source.Type().ConvertibleTo(target) {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	if target.Kind() == reflect.Int || target.Kind() == reflect.Int64 {
		return coerceInteger(value, source, target)
	}
	if target.Kind() == reflect.Float64 {
		return coerceFloat(value, source, target)
	}
	return nil, fmt.Errorf("got %T, want %s", value, target)
}

func coerceInteger(value any, source reflect.Value, target reflect.Type) (any, error) {
	bits := target.Bits()
	switch source.Kind() {
	case reflect.Int, reflect.Int64:
		integer := source.Int()
		if bits < 64 {
			minimum := -(int64(1) << (bits - 1))
			maximum := (int64(1) << (bits - 1)) - 1
			if integer < minimum || integer > maximum {
				return nil, fmt.Errorf("integer %d is outside %s range", integer, target)
			}
		}
	case reflect.Float64:
		number := source.Float()
		if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
			return nil, fmt.Errorf("got %T, want an integer %s", value, target)
		}
		limit := math.Ldexp(1, bits-1)
		if number < -limit || number >= limit {
			return nil, fmt.Errorf("integer %v is outside %s range", number, target)
		}
	case reflect.Invalid, reflect.Bool, reflect.Int8, reflect.Int16, reflect.Int32,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.Chan,
		reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice,
		reflect.String, reflect.Struct, reflect.UnsafePointer:
		return nil, fmt.Errorf("got %T, want an integer %s", value, target)
	}
	return source.Convert(target).Interface(), nil
}

func coerceFloat(value any, source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() < reflect.Int || source.Kind() > reflect.Float64 {
		return nil, fmt.Errorf("got %T, want float64", value)
	}
	return source.Convert(target).Interface(), nil
}
