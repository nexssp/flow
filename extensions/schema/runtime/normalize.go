package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
)

// NormalizeObject returns the JSON-visible fields of value as a generic object.
// It follows encoding/json semantics for field visibility, json tags, embedded
// fields, pointers, custom marshalers, and omitempty. Nested objects become
// map[string]any, arrays become []any, and JSON numbers become float64. Native
// time.Duration values are restored in the decoded view so duration schemas can
// validate them without a JSON-number round trip.
//
// A nil value, nil pointer, or value that encodes as a non-object is rejected.
// The input is not modified. Use the returned view for inspection or
// validation; retain the original value when typed output must be preserved.
func NormalizeObject(value any) (map[string]any, error) {
	if object, ok := value.(map[string]any); ok && object != nil {
		if normalized, ok := normalizeJSONNativeValue(object); ok {
			if object, ok := normalized.(map[string]any); ok {
				return object, nil
			}
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: encode object: %v", err))
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, xerr.Validation(fmt.Sprintf("schema: expected object, got %T", value))
	}

	var normalized map[string]any
	if err := json.Unmarshal(trimmed, &normalized); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: decode object: %v", err))
	}
	normalized, _ = restoreTypedDurations(normalized, reflect.ValueOf(value)).(map[string]any)
	return normalized, nil
}

// NormalizeArray returns the JSON-visible elements of value as generic values.
// It follows encoding/json semantics and restores native time.Duration values
// for schema validation. The input is not modified.
func NormalizeArray(value any) ([]any, error) {
	if array, ok := value.([]any); ok && array != nil {
		if normalized, ok := normalizeJSONNativeValue(array); ok {
			if array, ok := normalized.([]any); ok {
				return array, nil
			}
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: encode array: %v", err))
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, xerr.Validation(fmt.Sprintf("schema: expected array, got %T", value))
	}

	var normalized []any
	if err := json.Unmarshal(trimmed, &normalized); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema: decode array: %v", err))
	}
	normalized, _ = restoreTypedDurations(normalized, reflect.ValueOf(value)).([]any)
	return normalized, nil
}

// normalizeJSONNativeValue recognizes values that already have their JSON
// decoded shape and returns an equivalent fresh copy. Values with structs,
// custom marshalers, typed numbers such as time.Duration, or other shapes fall
// back to the encoding/json path so its semantics remain authoritative.
func normalizeJSONNativeValue(value any) (any, bool) {
	switch current := value.(type) {
	case nil, bool, string:
		return current, true
	case float64:
		if math.IsNaN(current) || math.IsInf(current, 0) {
			return nil, false
		}
		return current, true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32:
		return jsonNumberAsFloat64(current), true
	case map[string]any:
		normalized := make(map[string]any, len(current))
		for key, item := range current {
			converted, ok := normalizeJSONNativeValue(item)
			if !ok {
				return nil, false
			}
			normalized[key] = converted
		}
		return normalized, true
	case []any:
		normalized := make([]any, len(current))
		for index, item := range current {
			converted, ok := normalizeJSONNativeValue(item)
			if !ok {
				return nil, false
			}
			normalized[index] = converted
		}
		return normalized, true
	default:
		return nil, false
	}
}

func jsonNumberAsFloat64(value any) float64 {
	switch number := value.(type) {
	case int:
		return float64(number)
	case int8:
		return float64(number)
	case int16:
		return float64(number)
	case int32:
		return float64(number)
	case int64:
		return float64(number)
	case uint:
		return float64(number)
	case uint8:
		return float64(number)
	case uint16:
		return float64(number)
	case uint32:
		return float64(number)
	case uint64:
		return float64(number)
	case float32:
		return float64(number)
	default:
		return 0
	}
}

var durationType = reflect.TypeFor[time.Duration]()

func restoreTypedDurations(normalized any, source reflect.Value) any {
	source = indirectValue(source)
	if !source.IsValid() {
		return normalized
	}
	if source.Type() == durationType {
		if source.CanInterface() {
			return source.Interface()
		}
		return normalized
	}

	switch target := normalized.(type) {
	case map[string]any:
		for name, child := range target {
			if sourceChild, ok := jsonFieldValue(source, name); ok {
				target[name] = restoreTypedDurations(child, sourceChild)
			}
		}
	case []any:
		if source.Kind() == reflect.Slice || source.Kind() == reflect.Array {
			limit := min(len(target), source.Len())
			for i := range limit {
				target[i] = restoreTypedDurations(target[i], source.Index(i))
			}
		}
	}
	return normalized
}

func indirectValue(value reflect.Value) reflect.Value {
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return reflect.Value{}
		}
		value = value.Elem()
	}
	return value
}

func jsonFieldValue(source reflect.Value, name string) (reflect.Value, bool) {
	source = indirectValue(source)
	if !source.IsValid() {
		return reflect.Value{}, false
	}
	if source.Kind() == reflect.Map {
		key := reflect.ValueOf(name)
		if !key.Type().ConvertibleTo(source.Type().Key()) {
			return reflect.Value{}, false
		}
		value := source.MapIndex(key.Convert(source.Type().Key()))
		return value, value.IsValid()
	}
	if source.Kind() == reflect.Struct {
		for i := range source.NumField() {
			field := source.Type().Field(i)
			if field.PkgPath != "" {
				continue
			}
			tagName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if tagName == "-" {
				continue
			}
			fieldValue := source.Field(i)
			if field.Anonymous && tagName == "" {
				if embedded, ok := jsonFieldValue(fieldValue, name); ok {
					return embedded, true
				}
				continue
			}
			if tagName == "" {
				tagName = field.Name
			}
			if tagName == name {
				return fieldValue, true
			}
		}
	}
	return reflect.Value{}, false
}
