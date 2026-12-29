package runner

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"time"

	exprruntime "github.com/expr-lang/expr/vm/runtime"
)

// GeneratedProjectionBuiltin evaluates expr-lang builtins that operate on
// generic JSON-like values for generated projections without constructing an
// expression VM.
//
//nolint:gocyclo // Flat dispatch over expr-lang builtins.
func GeneratedProjectionBuiltin(name string, arguments ...any) (any, error) {
	requireCount := func(expected ...int) error {
		if slices.Contains(expected, len(arguments)) {
			return nil
		}
		return fmt.Errorf("%s: invalid number of arguments (expected %v, got %d)", name, expected, len(arguments))
	}
	sequence := generatedProjectionSequenceOf
	switch name {
	case "toJSON":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		encoded, err := json.MarshalIndent(arguments[0], "", "  ")
		if err != nil {
			return nil, fmt.Errorf("toJSON: %w", err)
		}
		return string(encoded), nil
	case "fromJSON":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		text, ok := arguments[0].(string)
		if !ok {
			return nil, fmt.Errorf("fromJSON: argument must be a string, got %T", arguments[0])
		}
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, fmt.Errorf("fromJSON: %w", err)
		}
		return decoded, nil
	case "concat":
		if len(arguments) == 0 {
			return []any{}, nil
		}
		out := make([]any, 0)
		for index, argument := range arguments {
			items, err := sequence(argument)
			if err != nil {
				return nil, fmt.Errorf("%s: argument %d: %w", name, index+1, err)
			}
			for itemIndex := range items.Len() {
				out = append(out, items.At(itemIndex))
			}
		}
		return out, nil
	case "flatten":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		out := make([]any, 0)
		var walk func(reflect.Value, int) error
		walk = func(value reflect.Value, depth int) error {
			if depth > 256 {
				return errors.New("flatten: nesting exceeds supported depth")
			}
			for index := range value.Len() {
				item := value.Index(index)
				for item.Kind() == reflect.Interface || item.Kind() == reflect.Pointer {
					if item.IsNil() {
						out = append(out, nil)
						item = reflect.Value{}
						break
					}
					item = item.Elem()
				}
				if !item.IsValid() {
					continue
				}
				if item.Kind() == reflect.Array || item.Kind() == reflect.Slice {
					if err := walk(item, depth+1); err != nil {
						return err
					}
					continue
				}
				out = append(out, item.Interface())
			}
			return nil
		}
		root := reflect.ValueOf(arguments[0])
		if !root.IsValid() || root.Kind() != reflect.Array && root.Kind() != reflect.Slice {
			return nil, fmt.Errorf("flatten: argument must be an array or slice, got %T", arguments[0])
		}
		if err := walk(root, 0); err != nil {
			return nil, err
		}
		return out, nil
	case "get":
		if len(arguments) < 2 {
			return nil, fmt.Errorf("get: invalid number of arguments (expected at least 2, got %d)", len(arguments))
		}
		return generatedProjectionGet(arguments[0], arguments[1])
	case "max", "min":
		if len(arguments) == 0 {
			return nil, nil //nolint:nilnil // Expr returns nil when no comparable values exist.
		}
		less := exprruntime.Less
		var best any
		found := false
		var visit func(any) error
		visit = func(value any) error {
			if value == nil {
				return nil
			}
			reflected := reflect.ValueOf(value)
			for reflected.Kind() == reflect.Interface || reflected.Kind() == reflect.Pointer {
				if reflected.IsNil() {
					return nil
				}
				reflected = reflected.Elem()
			}
			if reflected.Kind() == reflect.Array || reflected.Kind() == reflect.Slice {
				for index := range reflected.Len() {
					if err := visit(reflected.Index(index).Interface()); err != nil {
						return err
					}
				}
				return nil
			}
			if !found {
				best, found = value, true
				return nil
			}
			if name == "max" {
				if less(best, value) {
					best = value
				}
			} else if less(value, best) {
				best = value
			}
			return nil
		}
		for _, argument := range arguments {
			if err := visit(argument); err != nil {
				return nil, err
			}
		}
		return best, nil
	case "now":
		if len(arguments) == 0 {
			return time.Now(), nil
		}
		if err := requireCount(1); err != nil {
			return nil, err
		}
		location, ok := arguments[0].(*time.Location)
		if !ok {
			return nil, fmt.Errorf("now: argument must be a timezone, got %T", arguments[0])
		}
		return time.Now().In(location), nil
	case "reverse":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		items, err := sequence(arguments[0])
		if err != nil {
			return nil, fmt.Errorf("reverse: %w", err)
		}
		out := make([]any, items.Len())
		for index := range items.Len() {
			out[items.Len()-1-index] = items.At(index)
		}
		return out, nil
	case "sort":
		if err := requireCount(1, 2); err != nil {
			return nil, err
		}
		items, err := sequence(arguments[0])
		if err != nil {
			return nil, fmt.Errorf("sort: %w", err)
		}
		descending := false
		if len(arguments) == 2 {
			order, ok := arguments[1].(string)
			if !ok || order != "asc" && order != "desc" {
				return nil, errors.New("sort: order must be \"asc\" or \"desc\"")
			}
			descending = order == "desc"
		}
		out := make([]any, items.Len())
		for index := range items.Len() {
			out[index] = items.At(index)
		}
		sort.SliceStable(out, func(left, right int) bool {
			if descending {
				return exprruntime.More(out[left], out[right])
			}
			return exprruntime.Less(out[left], out[right])
		})
		return out, nil
	case "first", "last":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		items, err := sequence(arguments[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if items.Len() == 0 {
			return nil, nil //nolint:nilnil // Empty sequence has a nil endpoint in expr.
		}
		if name == "first" {
			return items.At(0), nil
		}
		return items.At(items.Len() - 1), nil
	case "keys", "values":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		reflected := reflect.ValueOf(arguments[0])
		if !reflected.IsValid() || reflected.Kind() != reflect.Map {
			return nil, fmt.Errorf("%s: argument must be a map, got %T", name, arguments[0])
		}
		out := make([]any, 0, reflected.Len())
		iterator := reflected.MapRange()
		for iterator.Next() {
			if name == "keys" {
				out = append(out, iterator.Key().Interface())
			} else {
				out = append(out, iterator.Value().Interface())
			}
		}
		return out, nil
	case "toPairs":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		reflected := reflect.ValueOf(arguments[0])
		if !reflected.IsValid() || reflected.Kind() != reflect.Map {
			return nil, fmt.Errorf("toPairs: argument must be a map, got %T", arguments[0])
		}
		out := make([]any, 0, reflected.Len())
		iterator := reflected.MapRange()
		for iterator.Next() {
			out = append(out, []any{iterator.Key().Interface(), iterator.Value().Interface()})
		}
		return out, nil
	case "fromPairs":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		items, err := sequence(arguments[0])
		if err != nil {
			return nil, fmt.Errorf("fromPairs: %w", err)
		}
		out := make(map[any]any, items.Len())
		for index := range items.Len() {
			pair, err := sequence(items.At(index))
			if err != nil || pair.Len() != 2 {
				return nil, fmt.Errorf("fromPairs: item %d must contain exactly two values", index)
			}
			key, value := pair.At(0), pair.At(1)
			if key != nil && !reflect.TypeOf(key).Comparable() {
				return nil, fmt.Errorf("fromPairs: item %d key is not comparable", index)
			}
			out[key] = value
		}
		return out, nil
	case "toBase64":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		text, ok := arguments[0].(string)
		if !ok {
			return nil, fmt.Errorf("toBase64: argument must be a string, got %T", arguments[0])
		}
		return base64.StdEncoding.EncodeToString([]byte(text)), nil
	case "fromBase64":
		if err := requireCount(1); err != nil {
			return nil, err
		}
		text, ok := arguments[0].(string)
		if !ok {
			return nil, fmt.Errorf("fromBase64: argument must be a string, got %T", arguments[0])
		}
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("fromBase64: %w", err)
		}
		return string(decoded), nil
	default:
		return nil, fmt.Errorf("function %q is not in the generated subset", name)
	}
}

func generatedProjectionGet(from, key any) (any, error) {
	if from == nil {
		return nil, nil //nolint:nilnil // Missing members evaluate to nil in expr.
	}
	reflected := reflect.ValueOf(from)
	if name, ok := key.(string); ok && reflected.IsValid() && reflected.NumMethod() > 0 {
		if method := reflected.MethodByName(name); method.IsValid() {
			return method.Interface(), nil
		}
	}
	if reflected.IsValid() {
		//nolint:exhaustive // All non-container kinds use dynamic member lookup below.
		switch reflected.Kind() {
		case reflect.Array, reflect.Slice, reflect.String:
			index := exprruntime.ToInt(key)
			if index < 0 {
				index += reflected.Len()
			}
			if index >= 0 && index < reflected.Len() {
				return reflected.Index(index).Interface(), nil
			}
			return nil, nil //nolint:nilnil // Out-of-range lookups evaluate to nil.
		case reflect.Struct:
			if name, ok := key.(string); ok {
				if value, found := exprruntime.StructField(reflected, name); found {
					return value, nil
				}
			}
			return nil, nil //nolint:nilnil // Missing struct fields evaluate to nil.
		default:
			return GeneratedProjectionMember(from, key, true)
		}
	}
	return GeneratedProjectionMember(from, key, true)
}

// GeneratedProjectionCount counts sequence items whose predicate is truthy.
func GeneratedProjectionCount(sequence any, callback func(any, int) (any, error)) (int, error) {
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return 0, err
	}
	count := 0
	for index := range items.Len() {
		item := items.At(index)
		result, err := callback(item, index)
		if err != nil {
			return 0, err
		}
		matched, err := GeneratedProjectionCondition(result)
		if err != nil {
			return 0, fmt.Errorf("count predicate: %w", err)
		}
		if matched {
			count++
		}
	}
	return count, nil
}
