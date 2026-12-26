package runner

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
)

const generatedProjectionFunctionsKey = "__generated_projection_functions__"

// GeneratedProjectionFunction is a source-local pure function lowered to Go.
type GeneratedProjectionFunction func(map[string]any, []any) (any, error)

// GeneratedProjectionSlice applies expr-lang slice bound normalization to a
// dynamic array, slice, or string without compiling an expression at runtime.
func GeneratedProjectionSlice(value, from any, hasFrom bool, to any, hasTo, optional bool) (any, error) {
	reflected, err := generatedProjectionSliceValue(value, optional)
	if err != nil {
		return nil, err
	}
	if !reflected.IsValid() {
		//nolint:nilnil // Optional access to a nil value has source semantics of nil, nil.
		return nil, nil
	}
	start, end, err := generatedProjectionSliceBounds(reflected.Len(), from, hasFrom, to, hasTo)
	if err != nil {
		return nil, err
	}
	if reflected.Kind() == reflect.Array && !reflected.CanAddr() {
		arrayCopy := reflect.New(reflected.Type()).Elem()
		arrayCopy.Set(reflected)
		reflected = arrayCopy
	}
	return reflected.Slice(start, end).Interface(), nil
}

func generatedProjectionSliceValue(value any, optional bool) (reflect.Value, error) {
	reflected := reflect.ValueOf(value)
	for reflected.IsValid() && (reflected.Kind() == reflect.Interface || reflected.Kind() == reflect.Pointer) {
		if reflected.IsNil() {
			if optional {
				return reflect.Value{}, nil
			}
			return reflect.Value{}, fmt.Errorf("cannot slice nil %T", value)
		}
		reflected = reflected.Elem()
	}
	if !reflected.IsValid() {
		if optional {
			return reflect.Value{}, nil
		}
		return reflect.Value{}, fmt.Errorf("cannot slice %T", value)
	}
	kind := reflected.Kind()
	if kind != reflect.Array && kind != reflect.Slice && kind != reflect.String {
		return reflect.Value{}, fmt.Errorf("cannot slice %T", value)
	}
	return reflected, nil
}

func generatedProjectionSliceBounds(length int, from any, hasFrom bool, to any, hasTo bool) (startIndex, endIndex int, err error) {
	start, end := int64(0), int64(length)
	if hasFrom {
		var ok bool
		start, ok = generatedProjectionSliceIndex(from)
		if !ok {
			return 0, 0, fmt.Errorf("slice start must be an integer, got %T", from)
		}
	}
	if hasTo {
		var ok bool
		end, ok = generatedProjectionSliceIndex(to)
		if !ok {
			return 0, 0, fmt.Errorf("slice end must be an integer, got %T", to)
		}
	}
	length64 := int64(length)
	if start < 0 {
		start += length64
	}
	if start < 0 {
		start = 0
	}
	if end < 0 {
		end += length64
	}
	if end < 0 {
		end = 0
	}
	if end > length64 {
		end = length64
	}
	if start > end {
		start = end
	}
	return int(start), int(end), nil
}

func generatedProjectionSliceIndex(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int8:
		return int64(number), true
	case int16:
		return int64(number), true
	case int32:
		return int64(number), true
	case int64:
		return number, true
	case uint:
		if uint64(number) > math.MaxInt64 {
			return 0, false
		}
		return int64(number), true
	case uint8:
		return int64(number), true
	case uint16:
		return int64(number), true
	case uint32:
		return int64(number), true
	case uint64:
		if number > math.MaxInt64 {
			return 0, false
		}
		return int64(number), true
	case uintptr:
		if uint64(number) > math.MaxInt64 {
			return 0, false
		}
		return int64(number), true
	case float32:
		return generatedProjectionFloatSliceIndex(float64(number))
	case float64:
		return generatedProjectionFloatSliceIndex(number)
	default:
		return 0, false
	}
}

func generatedProjectionFloatSliceIndex(number float64) (int64, bool) {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	limit := math.Ldexp(1, 63)
	if number < -limit || number >= limit {
		return 0, false
	}
	return int64(number), true
}

// GeneratedProjectionCall invokes a function value with the reflection rules
// used by source expressions, returning errors instead of leaking panics.
func GeneratedProjectionCall(callee any, arguments []any) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = nil
			err = fmt.Errorf("projection function call failed: %v", recovered)
		}
	}()
	function, err := generatedProjectionCallable(callee)
	if err != nil {
		return nil, err
	}
	inputs, err := generatedProjectionCallInputs(function.Type(), arguments)
	if err != nil {
		return nil, err
	}
	return generatedProjectionCallResult(function.Call(inputs))
}

func generatedProjectionCallable(callee any) (reflect.Value, error) {
	function := reflect.ValueOf(callee)
	for function.IsValid() && (function.Kind() == reflect.Interface || function.Kind() == reflect.Pointer) {
		if function.IsNil() {
			return reflect.Value{}, errors.New("cannot call nil projection function")
		}
		function = function.Elem()
	}
	if !function.IsValid() || function.Kind() != reflect.Func {
		return reflect.Value{}, fmt.Errorf("projection call target must be a function, got %T", callee)
	}
	return function, nil
}

func generatedProjectionCallInputs(functionType reflect.Type, arguments []any) ([]reflect.Value, error) {
	inputCount := functionType.NumIn()
	if functionType.IsVariadic() {
		inputCount--
		if len(arguments) < inputCount {
			return nil, fmt.Errorf("projection function expects at least %d arguments, got %d", inputCount, len(arguments))
		}
	} else if len(arguments) != inputCount {
		return nil, fmt.Errorf("projection function expects %d arguments, got %d", inputCount, len(arguments))
	}
	inputs := make([]reflect.Value, len(arguments))
	for index, argument := range arguments {
		parameterType := generatedProjectionParameterType(functionType, inputCount, index)
		if argument == nil {
			inputs[index] = reflect.Zero(parameterType)
			continue
		}
		argumentValue := reflect.ValueOf(argument)
		if !argumentValue.Type().AssignableTo(parameterType) {
			return nil, fmt.Errorf("projection function argument %d has type %s, want %s", index, argumentValue.Type(), parameterType)
		}
		inputs[index] = argumentValue
	}
	return inputs, nil
}

func generatedProjectionParameterType(functionType reflect.Type, inputCount, index int) reflect.Type {
	if functionType.IsVariadic() && index >= inputCount {
		return functionType.In(functionType.NumIn() - 1).Elem()
	}
	return functionType.In(index)
}

func generatedProjectionCallResult(outputs []reflect.Value) (any, error) {
	if len(outputs) == 0 {
		return nil, errors.New("projection function must return a value")
	}
	if len(outputs) == 2 && outputs[1].Type() == reflect.TypeFor[error]() && !outputs[1].IsNil() {
		callError, ok := reflect.TypeAssert[error](outputs[1])
		if !ok {
			return nil, errors.New("projection function returned an invalid error value")
		}
		return nil, callError
	}
	return outputs[0].Interface(), nil
}

// GeneratedProjectionCallNamed invokes a source-local @func lowered into the
// generated function table stored in the current expression environment.
func GeneratedProjectionCallNamed(environment map[string]any, name string, arguments []any) (any, error) {
	functions, _ := environment[generatedProjectionFunctionsKey].(map[string]GeneratedProjectionFunction)
	function := functions[name]
	if function == nil {
		return nil, fmt.Errorf("generated projection function %q is unavailable", name)
	}
	value, err := function(environment, arguments)
	if err != nil {
		return nil, fmt.Errorf("@func %s: %w", name, err)
	}
	return value, nil
}

// GeneratedProjectionCallNamedOrValue calls a lowered @func when name resolves
// in the generated function table, otherwise it invokes the dynamic Go value.
func GeneratedProjectionCallNamedOrValue(environment map[string]any, name string, callee any, arguments []any) (any, error) {
	functions, _ := environment[generatedProjectionFunctionsKey].(map[string]GeneratedProjectionFunction)
	if functions[name] != nil {
		return GeneratedProjectionCallNamed(environment, name, arguments)
	}
	return GeneratedProjectionCall(callee, arguments)
}

// GeneratedProjectionFunctionEnvironment gives a lowered @func only its own
// parameters and access to the source-local generated function table.
func GeneratedProjectionFunctionEnvironment(environment map[string]any) map[string]any {
	functions, _ := environment[generatedProjectionFunctionsKey].(map[string]GeneratedProjectionFunction)
	local := map[string]any{generatedProjectionFunctionsKey: functions}
	// @func bodies share the caller's budget.
	if budget, ok := environment[generatedProjectionBudgetKey]; ok {
		local[generatedProjectionBudgetKey] = budget
	}
	return local
}

// GeneratedProjectionFunctionArgumentCount reports a source-local @func arity
// mismatch without exposing generated implementation details.
func GeneratedProjectionFunctionArgumentCount(name string, want, got int) error {
	return fmt.Errorf("@func %s expects %d arguments, got %d", name, want, got)
}

// GeneratedProjectionCoerceFunctionValue applies @func's declared argument or
// result conversion to a direct-Go generated function call.
func GeneratedProjectionCoerceFunctionValue(value any, typeName string) (any, error) {
	target, ok := generatedProjectionFunctionType(typeName)
	if !ok {
		return nil, fmt.Errorf("unsupported @func type %q", typeName)
	}
	return generatedProjectionCoerce(value, target)
}

func generatedProjectionFunctionType(name string) (reflect.Type, bool) {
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
		elementType, valid := generatedProjectionFunctionType(element)
		if !valid {
			return nil, false
		}
		return reflect.SliceOf(elementType), true
	}
	if element, ok := strings.CutPrefix(name, "map[string]"); ok {
		elementType, valid := generatedProjectionFunctionType(element)
		if !valid {
			return nil, false
		}
		return reflect.MapOf(reflect.TypeFor[string](), elementType), true
	}
	return nil, false
}

func generatedProjectionCoerce(value any, target reflect.Type) (any, error) {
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
		return generatedProjectionCoerceSlice(source, target)
	}
	if target.Kind() == reflect.Map {
		return generatedProjectionCoerceMap(source, target)
	}
	return generatedProjectionCoerceScalar(value, source, target)
}

func generatedProjectionCoerceSlice(source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() != reflect.Slice && source.Kind() != reflect.Array {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	result := reflect.MakeSlice(target, source.Len(), source.Len())
	for index := range source.Len() {
		converted, err := generatedProjectionCoerce(source.Index(index).Interface(), target.Elem())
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

func generatedProjectionCoerceMap(source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() != reflect.Map {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	result := reflect.MakeMapWithSize(target, source.Len())
	iterator := source.MapRange()
	for iterator.Next() {
		key, err := generatedProjectionCoerceMapKey(iterator.Key(), target.Key())
		if err != nil {
			return nil, err
		}
		converted, err := generatedProjectionCoerce(iterator.Value().Interface(), target.Elem())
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

func generatedProjectionCoerceMapKey(key reflect.Value, target reflect.Type) (reflect.Value, error) {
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

func generatedProjectionCoerceScalar(value any, source reflect.Value, target reflect.Type) (any, error) {
	if !source.Type().ConvertibleTo(target) {
		return nil, fmt.Errorf("got %s, want %s", source.Type(), target)
	}
	if target.Kind() == reflect.Int || target.Kind() == reflect.Int64 {
		return generatedProjectionCoerceInteger(value, source, target)
	}
	if target.Kind() == reflect.Float64 {
		return generatedProjectionCoerceFloat(value, source, target)
	}
	return nil, fmt.Errorf("got %T, want %s", value, target)
}

func generatedProjectionCoerceInteger(value any, source reflect.Value, target reflect.Type) (any, error) {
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

func generatedProjectionCoerceFloat(value any, source reflect.Value, target reflect.Type) (any, error) {
	if source.Kind() < reflect.Int || source.Kind() > reflect.Float64 {
		return nil, fmt.Errorf("got %T, want float64", value)
	}
	return source.Convert(target).Interface(), nil
}
