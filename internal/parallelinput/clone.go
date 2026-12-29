// Package parallelinput provides branch-local copies for the mutable container
// values shared by Flow's parallel expressions.
package parallelinput

import "reflect"

type visit struct {
	typ      reflect.Type
	pointer  uintptr
	length   int
	capacity int
}

// Clone recursively copies maps, slices, and pointers reachable through
// interfaces, arrays, and exported struct fields. Map keys, functions, channels,
// and inaccessible struct fields are preserved as-is and must be immutable while
// parallel branches execute. Arbitrary Go objects can have type-specific
// ownership semantics that a generic deep copy cannot safely reproduce.
func Clone(value any) any {
	if value == nil {
		return nil
	}
	reflected := reflect.ValueOf(value)
	//nolint:exhaustive // Container kinds continue through cloneValue below.
	switch reflected.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.Chan, reflect.Func, reflect.String, reflect.UnsafePointer:
		return value
	}
	return cloneValue(reflected, make(map[visit]reflect.Value)).Interface()
}

func cloneValue(value reflect.Value, seen map[visit]reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		cloned := reflect.New(value.Type()).Elem()
		cloned.Set(cloneValue(value.Elem(), seen))
		return cloned
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		key := visit{typ: value.Type(), pointer: value.Pointer()}
		if cloned, ok := seen[key]; ok {
			return cloned
		}
		cloned := reflect.MakeMapWithSize(value.Type(), value.Len())
		seen[key] = cloned
		iterator := value.MapRange()
		for iterator.Next() {
			cloned.SetMapIndex(iterator.Key(), cloneValue(iterator.Value(), seen))
		}
		return cloned
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		key := visit{
			typ:      value.Type(),
			pointer:  value.Pointer(),
			length:   value.Len(),
			capacity: value.Cap(),
		}
		if cloned, ok := seen[key]; ok {
			return cloned
		}
		cloned := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		seen[key] = cloned
		for index := range value.Len() {
			cloned.Index(index).Set(cloneValue(value.Index(index), seen))
		}
		return cloned
	case reflect.Array:
		cloned := reflect.New(value.Type()).Elem()
		for index := range value.Len() {
			cloned.Index(index).Set(cloneValue(value.Index(index), seen))
		}
		return cloned
	case reflect.Struct:
		cloned := reflect.New(value.Type()).Elem()
		cloned.Set(value)
		for index := range value.NumField() {
			field := value.Type().Field(index)
			if field.PkgPath != "" {
				continue
			}
			cloned.Field(index).Set(cloneValue(value.Field(index), seen))
		}
		return cloned
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		key := visit{typ: value.Type(), pointer: value.Pointer()}
		if cloned, ok := seen[key]; ok {
			return cloned
		}
		cloned := reflect.New(value.Type().Elem())
		seen[key] = cloned
		cloned.Elem().Set(cloneValue(value.Elem(), seen))
		return cloned
	case reflect.Invalid,
		reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.Chan, reflect.Func, reflect.String, reflect.UnsafePointer:
		return value
	}
	return value
}
