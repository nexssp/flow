package runner

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// generatedProjectionStringMaxBytes bounds the result of string-producing
// projection builtins. It matches Flow's default expression memory allowance
// closely enough to reject multiplicative allocation attacks before strings.Repeat
// or strings.Join can allocate the result.
const generatedProjectionStringMaxBytes = 64 << 20

// GeneratedProjectionStringBuiltin evaluates expr-lang's string builtins for
// generated projections without constructing an expression VM.
//
//nolint:gocyclo // Flat dispatch over expr-lang string builtins.
func GeneratedProjectionStringBuiltin(name string, arguments ...any) (any, error) {
	str := func(index int) (string, error) {
		if index >= len(arguments) {
			return "", fmt.Errorf("%s: missing argument %d", name, index+1)
		}
		value, ok := arguments[index].(string)
		if !ok {
			return "", fmt.Errorf("%s: argument %d must be a string, got %T", name, index+1, arguments[index])
		}
		return value, nil
	}
	arity := func(lo, hi int) error {
		if len(arguments) >= lo && len(arguments) <= hi {
			return nil
		}
		expected := strconv.Itoa(lo)
		if lo != hi {
			expected = fmt.Sprintf("%d or %d", lo, hi)
		}
		return fmt.Errorf("invalid number of arguments for %s (expected %s, got %d)", name, expected, len(arguments))
	}
	intArg := func(index int) (int, error) {
		count, err := generatedStringCount(arguments[index])
		if err != nil {
			return 0, fmt.Errorf("%s: argument %d must be an integer: %w", name, index+1, err)
		}
		return count, nil
	}
	switch name {
	case "upper", "lower":
		if err := arity(1, 1); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		if name == "upper" {
			return strings.ToUpper(value), nil
		}
		return strings.ToLower(value), nil
	case "trim":
		if err := arity(1, 2); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		if len(arguments) == 1 {
			return strings.TrimSpace(value), nil
		}
		cutset, err := str(1)
		if err != nil {
			return nil, err
		}
		return strings.Trim(value, cutset), nil
	case "trimPrefix", "trimSuffix":
		if err := arity(1, 2); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		cutset := " "
		if len(arguments) == 2 {
			if cutset, err = str(1); err != nil {
				return nil, err
			}
		}
		if name == "trimPrefix" {
			return strings.TrimPrefix(value, cutset), nil
		}
		return strings.TrimSuffix(value, cutset), nil
	case "replace":
		if err := arity(3, 4); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		oldValue, err := str(1)
		if err != nil {
			return nil, err
		}
		newValue, err := str(2)
		if err != nil {
			return nil, err
		}
		count := -1
		if len(arguments) == 4 {
			if count, err = intArg(3); err != nil {
				return nil, err
			}
		}
		return strings.Replace(value, oldValue, newValue, count), nil
	case "split", "splitAfter":
		if err := arity(2, 3); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		separator, err := str(1)
		if err != nil {
			return nil, err
		}
		count := -1
		if len(arguments) == 3 {
			if count, err = intArg(2); err != nil {
				return nil, err
			}
		}
		if name == "splitAfter" {
			return strings.SplitAfterN(value, separator, count), nil
		}
		return strings.SplitN(value, separator, count), nil
	case "repeat":
		if err := arity(2, 2); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		count, err := intArg(1)
		if err != nil {
			return nil, err
		}
		if count < 0 {
			return nil, fmt.Errorf("invalid argument for repeat (expected positive integer, got %d)", count)
		}
		if value != "" && count > generatedProjectionStringMaxBytes/len(value) {
			return nil, fmt.Errorf("memory budget exceeded: repeat result exceeds %d bytes", generatedProjectionStringMaxBytes)
		}
		return strings.Repeat(value, count), nil
	case "join":
		return generatedJoin(arguments, arity)
	case "indexOf", "lastIndexOf", "hasPrefix", "hasSuffix":
		if err := arity(2, 2); err != nil {
			return nil, err
		}
		value, err := str(0)
		if err != nil {
			return nil, err
		}
		needle, err := str(1)
		if err != nil {
			return nil, err
		}
		switch name {
		case "indexOf":
			return strings.Index(value, needle), nil
		case "lastIndexOf":
			return strings.LastIndex(value, needle), nil
		case "hasPrefix":
			return strings.HasPrefix(value, needle), nil
		default:
			return strings.HasSuffix(value, needle), nil
		}
	default:
		return nil, fmt.Errorf("string builtin %q is not supported", name)
	}
}

func generatedJoin(arguments []any, arity func(int, int) error) (any, error) {
	if err := arity(1, 2); err != nil {
		return nil, err
	}
	var parts []string
	switch values := arguments[0].(type) {
	case []string:
		parts = values
	case []any:
		parts = make([]string, len(values))
		for index, item := range values {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("join: item %d must be a string, got %T", index, item)
			}
			parts[index] = text
		}
	default:
		return nil, fmt.Errorf("invalid argument for join (type %T)", arguments[0])
	}
	glue := ""
	if len(arguments) == 2 {
		var ok bool
		glue, ok = arguments[1].(string)
		if !ok {
			return nil, fmt.Errorf("join: separator must be a string, got %T", arguments[1])
		}
	}
	size := 0
	for _, part := range parts {
		if len(part) > generatedProjectionStringMaxBytes-size {
			return nil, fmt.Errorf("memory budget exceeded: join result exceeds %d bytes", generatedProjectionStringMaxBytes)
		}
		size += len(part)
	}
	if len(parts) > 1 && glue != "" && len(parts)-1 > (generatedProjectionStringMaxBytes-size)/len(glue) {
		return nil, fmt.Errorf("memory budget exceeded: join result exceeds %d bytes", generatedProjectionStringMaxBytes)
	}
	return strings.Join(parts, glue), nil
}

func generatedStringCount(value any) (int, error) {
	if reflected := reflect.ValueOf(value); reflected.IsValid() && reflected.Kind() == reflect.Uintptr {
		return 0, fmt.Errorf("unsupported integer type %T", value)
	}
	count, ok := generatedToInt64(value)
	if !ok {
		if reflected := reflect.ValueOf(value); reflected.IsValid() &&
			(reflected.Kind() == reflect.Uint64 || reflected.Kind() == reflect.Uint) && reflected.Uint() > uint64(^uint(0)>>1) {
			return 0, fmt.Errorf("integer overflow converting %d to int", reflected.Uint())
		}
		return 0, fmt.Errorf("unsupported integer type %T", value)
	}
	if int64(int(count)) != count {
		return 0, fmt.Errorf("integer overflow converting %d to int", count)
	}
	return int(count), nil
}

// GeneratedProjectionConvert mirrors expr-lang's int() and float()
// conversions for generated expression values.
func GeneratedProjectionConvert(value any, target string) (any, error) {
	switch target {
	case "int":
		if text, ok := value.(string); ok {
			parsed, err := strconv.Atoi(text)
			if err != nil {
				return nil, fmt.Errorf("invalid operation: int(%s)", text)
			}
			return parsed, nil
		}
		reflected := reflect.ValueOf(value)
		//nolint:exhaustive // Non-numeric kinds are rejected by the default branch.
		switch reflected.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return int(reflected.Int()), nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			unsigned := reflected.Uint()
			if unsigned > uint64(^uint(0)>>1) {
				return nil, fmt.Errorf("integer overflow converting %d to int", unsigned)
			}
			return int(unsigned), nil
		case reflect.Float32, reflect.Float64:
			return int(reflected.Float()), nil
		case reflect.Invalid:
			return nil, fmt.Errorf("invalid operation: int(%T)", value)
		default:
			if reflected.Type().ConvertibleTo(reflect.TypeFor[int]()) {
				return reflected.Convert(reflect.TypeFor[int]()).Interface(), nil
			}
			return nil, fmt.Errorf("invalid operation: int(%T)", value)
		}
	case "float":
		if text, ok := value.(string); ok {
			parsed, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid operation: float(%s)", text)
			}
			return parsed, nil
		}
		reflected := reflect.ValueOf(value)
		//nolint:exhaustive // Non-numeric kinds are rejected by the default branch.
		switch reflected.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return float64(reflected.Int()), nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return float64(reflected.Uint()), nil
		case reflect.Float32, reflect.Float64:
			return reflected.Float(), nil
		default:
			return nil, fmt.Errorf("invalid operation: float(%T)", value)
		}
	default:
		return nil, fmt.Errorf("unsupported conversion %q", target)
	}
}
