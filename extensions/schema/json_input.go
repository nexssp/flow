package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nexssp/kernel/xerr"
)

// ApplyJSONDefaults converts JSON input into schema values, restores duration
// fields from either duration strings or integer nanoseconds, and applies the
// declared defaults before generated typed actions decode their structs.
func ApplyJSONDefaults(schema Schema, data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: decode JSON input: %v", schema.Name, err))
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, xerr.Validation(fmt.Sprintf("schema %s: JSON input contains trailing values", schema.Name))
		}
		return nil, xerr.Validation(fmt.Sprintf("schema %s: decode trailing JSON input: %v", schema.Name, err))
	}
	values, ok := payload.(map[string]any)
	if !ok {
		return nil, xerr.Validation(fmt.Sprintf("schema %s: expected object, got %T", schema.Name, payload))
	}
	if err := normalizeJSONSchemaValues(schema, values); err != nil {
		return nil, err
	}
	return ApplyDefaults(schema, values)
}

// NormalizeInputObject prepares a generic action payload for schema validation.
// It restores duration and nested-schema values without mutating the caller's map.
func NormalizeInputObject(schema Schema, payload any) (map[string]any, error) {
	values, ok := payload.(map[string]any)
	if ok {
		var err error
		values, err = cloneInputMap(values, 0)
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		values, err = NormalizeObject(payload)
		if err != nil {
			return nil, err
		}
	}
	if err := normalizeJSONSchemaValues(schema, values); err != nil {
		return nil, err
	}
	return values, nil
}

const maxInputNesting = 128

func cloneInputMap(input map[string]any, depth int) (map[string]any, error) {
	if depth > maxInputNesting {
		return nil, xerr.Validation(fmt.Sprintf("schema input exceeds maximum nesting depth %d", maxInputNesting))
	}
	cloned := make(map[string]any, len(input))
	for key, value := range input {
		copied, err := cloneInputValue(value, depth+1)
		if err != nil {
			return nil, err
		}
		cloned[key] = copied
	}
	return cloned, nil
}

func cloneInputValue(value any, depth int) (any, error) {
	if depth > maxInputNesting {
		return nil, xerr.Validation(fmt.Sprintf("schema input exceeds maximum nesting depth %d", maxInputNesting))
	}
	switch typed := value.(type) {
	case map[string]any:
		return cloneInputMap(typed, depth)
	case []any:
		cloned := make([]any, len(typed))
		for index, item := range typed {
			copied, err := cloneInputValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			cloned[index] = copied
		}
		return cloned, nil
	default:
		return value, nil
	}
}

func normalizeJSONSchemaValues(schema Schema, values map[string]any) error {
	for index := range schema.Fields {
		field := &schema.Fields[index]
		value, present := values[field.JSONName]
		if !present || value == nil {
			continue
		}
		normalized, err := normalizeJSONFieldValue(*field, value)
		if err != nil {
			return fmt.Errorf("schema %s field %q: %w", schema.Name, field.JSONName, err)
		}
		values[field.JSONName] = normalized
	}
	return nil
}

func normalizeJSONFieldValue(field Field, value any) (any, error) {
	if field.Slice {
		items, ok := value.([]any)
		if !ok {
			return value, nil
		}
		element := field
		element.Slice = false
		for index, item := range items {
			if item == nil {
				continue
			}
			normalized, err := normalizeJSONFieldValue(element, item)
			if err != nil {
				return nil, fmt.Errorf("item [%d]: %w", index, err)
			}
			items[index] = normalized
		}
		return items, nil
	}
	if field.NestedSchema != nil {
		if nested, ok := value.(map[string]any); ok {
			if err := normalizeJSONSchemaValues(*field.NestedSchema, nested); err != nil {
				return nil, err
			}
			return ApplyDefaults(*field.NestedSchema, nested)
		}
		return value, nil
	}
	switch field.Kind {
	case KindString, KindBool, KindAny, KindStruct, KindSecret:
		return value, nil
	case KindDuration:
		return normalizeJSONDuration(value)
	case KindInt, KindFloat:
		if number, ok := value.(json.Number); ok {
			return normalizeJSONNumber(field, number)
		}
	}
	return value, nil
}

func normalizeJSONNumber(field Field, number json.Number) (any, error) {
	typeName := strings.TrimSpace(field.Type)
	typeName = strings.TrimPrefix(typeName, "*")
	typeName = strings.TrimPrefix(typeName, "[]")
	switch typeName {
	case "int":
		return decodeJSONNumber[int](number, field.Type)
	case "int8":
		return decodeJSONNumber[int8](number, field.Type)
	case goTypeInt16:
		return decodeJSONNumber[int16](number, field.Type)
	case goTypeInt32:
		return decodeJSONNumber[int32](number, field.Type)
	case goTypeInt64:
		return decodeJSONNumber[int64](number, field.Type)
	case "uint":
		return decodeJSONNumber[uint](number, field.Type)
	case goTypeUint8:
		return decodeJSONNumber[uint8](number, field.Type)
	case goTypeUint16:
		return decodeJSONNumber[uint16](number, field.Type)
	case goTypeUint32:
		return decodeJSONNumber[uint32](number, field.Type)
	case "uint64":
		return decodeJSONNumber[uint64](number, field.Type)
	case "float32":
		return decodeJSONNumber[float32](number, field.Type)
	case goTypeFloat64:
		return decodeJSONNumber[float64](number, field.Type)
	default:
		return nil, xerr.Validation(fmt.Sprintf("schema field %q has unsupported numeric Go type %q", field.JSONName, field.Type))
	}
}

func decodeJSONNumber[T any](number json.Number, typeName string) (any, error) {
	var value T
	if err := json.Unmarshal([]byte(number.String()), &value); err != nil {
		return nil, xerr.Validation(fmt.Sprintf("invalid numeric value %q for %s: %v", number, typeName, err))
	}
	return value, nil
}

func normalizeJSONDuration(value any) (time.Duration, error) {
	switch typed := value.(type) {
	case string:
		duration, err := time.ParseDuration(typed)
		if err != nil {
			return 0, xerr.Validation(fmt.Sprintf("invalid duration %q: %v", typed, err))
		}
		return duration, nil
	case json.Number:
		nanoseconds, err := strconv.ParseInt(string(typed), 10, 64)
		if err != nil {
			return 0, xerr.Validation(fmt.Sprintf("duration nanoseconds %q must be an integer in range: %v", typed, err))
		}
		return time.Duration(nanoseconds), nil
	case int:
		return time.Duration(typed), nil
	case int64:
		return time.Duration(typed), nil
	case float64:
		if math.Trunc(typed) != typed || typed >= math.Exp2(63) || typed < -math.Exp2(63) {
			return 0, xerr.Validation(fmt.Sprintf("duration nanoseconds %v must be an integer in range", typed))
		}
		return time.Duration(int64(typed)), nil
	default:
		return 0, xerr.Validation(fmt.Sprintf("duration must be a string or integer nanoseconds, got %T", value))
	}
}
