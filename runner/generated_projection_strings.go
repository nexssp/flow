package runner

import (
	"fmt"
	"reflect"
	"slices"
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
	stringArgument := func(index int) (string, error) {
		if index >= len(arguments) {
			return "", fmt.Errorf("%s: missing argument %d", name, index+1)
		}
		value, ok := arguments[index].(string)
		if !ok {
			return "", fmt.Errorf("%s: argument %d must be a string, got %T", name, index+1, arguments[index])
		}
		return value, nil
	}
	requireCount := func(expected ...int) error {
		if slices.Contains(expected, len(arguments)) {
			return nil
		}
		expectedText := strconv.Itoa(expected[0])
		if len(expected) == 2 {
			expectedText = fmt.Sprintf("%d or %d", expected[0], expected[1])
		}
		return fmt.Errorf("invalid number of arguments for %s (expected %s, got %d)", name, expectedText, len(arguments))
	}
	switch name {
	case "upper":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		return strings.ToUpper(value), nil
	case "lower":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		return strings.ToLower(value), nil
	case "trim":
		if err := requireCount(1, 2); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		if len(arguments) == 1 {
			return strings.TrimSpace(value), nil
		}
		cutset, err := stringArgument(1)
		if err != nil {
			return nil, err
		}
		return strings.Trim(value, cutset), nil
	case "trimPrefix", "trimSuffix":
		if err := requireCount(1, 2); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		cutset := " "
		if len(arguments) == 2 {
			cutset, err = stringArgument(1)
			if err != nil {
				return nil, err
			}
		}
		if name == "trimPrefix" {
			return strings.TrimPrefix(value, cutset), nil
		}
		return strings.TrimSuffix(value, cutset), nil
	case "replace":
		if err := requireCount(3, 4); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		oldValue, err := stringArgument(1)
		if err != nil {
			return nil, err
		}
		newValue, err := stringArgument(2)
		if err != nil {
			return nil, err
		}
		if len(arguments) == 3 {
			return strings.ReplaceAll(value, oldValue, newValue), nil
		}
		count, err := generatedStringCount(arguments[3])
		if err != nil {
			return nil, fmt.Errorf("%s: argument 4 must be an integer: %w", name, err)
		}
		return strings.Replace(value, oldValue, newValue, count), nil
	case "split", "splitAfter":
		if err := requireCount(2, 3); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		separator, err := stringArgument(1)
		if err != nil {
			return nil, err
		}
		if len(arguments) == 2 {
			if name == "splitAfter" {
				return strings.SplitAfter(value, separator), nil
			}
			return strings.Split(value, separator), nil
		}
		count, err := generatedStringCount(arguments[2])
		if err != nil {
			return nil, fmt.Errorf("%s: argument 3 must be an integer: %w", name, err)
		}
		if name == "splitAfter" {
			return strings.SplitAfterN(value, separator, count), nil
		}
		return strings.SplitN(value, separator, count), nil
	case "repeat":
		if err := requireCount(2); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		count, err := generatedStringCount(arguments[1])
		if err != nil {
			return nil, fmt.Errorf("%s: argument 2 must be an integer: %w", name, err)
		}
		if count < 0 {
			return nil, fmt.Errorf("invalid argument for repeat (expected positive integer, got %d)", count)
		}
		if value != "" && count > generatedProjectionStringMaxBytes/len(value) {
			return nil, fmt.Errorf("memory budget exceeded: repeat result exceeds %d bytes", generatedProjectionStringMaxBytes)
		}
		return strings.Repeat(value, count), nil
	case "join":
		if err := requireCount(1, 2); err != nil {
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
		if len(parts) > 1 {
			if glue != "" && len(parts)-1 > (generatedProjectionStringMaxBytes-size)/len(glue) {
				return nil, fmt.Errorf("memory budget exceeded: join result exceeds %d bytes", generatedProjectionStringMaxBytes)
			}
		}
		return strings.Join(parts, glue), nil
	case "indexOf", "lastIndexOf", "hasPrefix", "hasSuffix":
		if err := requireCount(2); err != nil {
			return nil, err
		}
		value, err := stringArgument(0)
		if err != nil {
			return nil, err
		}
		needle, err := stringArgument(1)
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

func generatedStringCount(value any) (int, error) {
	switch count := value.(type) {
	case int:
		return count, nil
	case int8:
		return int(count), nil
	case int16:
		return int(count), nil
	case int32:
		return int(count), nil
	case int64:
		return int(count), nil
	case uint:
		return int(count), nil
	case uint8:
		return int(count), nil
	case uint16:
		return int(count), nil
	case uint32:
		return int(count), nil
	case uint64:
		if count > uint64(^uint(0)>>1) {
			return 0, fmt.Errorf("integer overflow converting %d to int", count)
		}
		return int(count), nil
	default:
		return 0, fmt.Errorf("unsupported integer type %T", value)
	}
}

// GeneratedProjectionConvert mirrors expr-lang's int() and float()
// conversions for generated expression values.
//
//nolint:gocyclo // Flat dispatch over expr-lang numeric conversions.
func GeneratedProjectionConvert(value any, target string) (any, error) {
	switch target {
	case "int":
		switch current := value.(type) {
		case float32:
			return int(current), nil
		case float64:
			return int(current), nil
		case int:
			return current, nil
		case int8:
			return int(current), nil
		case int16:
			return int(current), nil
		case int32:
			return int(current), nil
		case int64:
			return int(current), nil
		case uint:
			return int(current), nil
		case uint8:
			return int(current), nil
		case uint16:
			return int(current), nil
		case uint32:
			return int(current), nil
		case uint64:
			if current > uint64(^uint(0)>>1) {
				return nil, fmt.Errorf("integer overflow converting %d to int", current)
			}
			return int(current), nil
		case string:
			parsed, err := strconv.Atoi(current)
			if err != nil {
				return nil, fmt.Errorf("invalid operation: int(%s)", current)
			}
			return parsed, nil
		default:
			if value != nil {
				reflected := reflect.ValueOf(value)
				if reflected.Type().ConvertibleTo(reflect.TypeFor[int]()) {
					return reflected.Convert(reflect.TypeFor[int]()).Interface(), nil
				}
			}
			return nil, fmt.Errorf("invalid operation: int(%T)", value)
		}
	case "float":
		switch current := value.(type) {
		case float32:
			return float64(current), nil
		case float64:
			return current, nil
		case int:
			return float64(current), nil
		case int8:
			return float64(current), nil
		case int16:
			return float64(current), nil
		case int32:
			return float64(current), nil
		case int64:
			return float64(current), nil
		case uint:
			return float64(current), nil
		case uint8:
			return float64(current), nil
		case uint16:
			return float64(current), nil
		case uint32:
			return float64(current), nil
		case uint64:
			return float64(current), nil
		case string:
			parsed, err := strconv.ParseFloat(current, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid operation: float(%s)", current)
			}
			return parsed, nil
		default:
			return nil, fmt.Errorf("invalid operation: float(%T)", value)
		}
	default:
		return nil, fmt.Errorf("unsupported conversion %q", target)
	}
}
