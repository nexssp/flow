package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

// GeneratedProjectionBinding is a statically compiled Flow value available to
// a generated projection under its lexical name.
type GeneratedProjectionBinding struct {
	Name   string
	Action action.AnyAction
}

// NewGeneratedProjection evaluates direct Go emitted from a projection AST.
// It does not parse or compile expression source at runtime.
func NewGeneratedProjection(
	position GeneratedPosition,
	bindings []GeneratedProjectionBinding,
	evaluate func(map[string]any) (any, error),
) action.AnyAction {
	return NewGeneratedProjectionWithFunctions(position, bindings, nil, evaluate)
}

// NewGeneratedProjectionWithFunctions evaluates direct Go emitted from a
// projection AST and its source-local @func declarations.
func NewGeneratedProjectionWithFunctions(
	position GeneratedPosition,
	bindings []GeneratedProjectionBinding,
	functions map[string]GeneratedProjectionFunction,
	evaluate func(map[string]any) (any, error),
) action.AnyAction {
	return action.New("projection.project", func(ctx context.Context, input any) (any, error) {
		if evaluate == nil {
			return nil, newGeneratedActionError(position, errors.New("generated projection has no evaluator"))
		}
		environment := GeneratedProjectionEnvironment(ctx, input)
		for _, binding := range bindings {
			if binding.Action == nil {
				return nil, newGeneratedActionError(position, fmt.Errorf("generated projection binding %q has no action", binding.Name))
			}
			value, err := action.InvokeAny(ctx, binding.Action, input)
			if err != nil {
				return nil, newGeneratedActionError(position, fmt.Errorf("projection binding %q: %w", binding.Name, err))
			}
			environment[binding.Name] = value
		}
		if len(functions) > 0 {
			environment[generatedProjectionFunctionsKey] = functions
		}
		value, err := evaluate(environment)
		if err != nil {
			return nil, newGeneratedActionError(position, err)
		}
		return value, nil
	}).Tag("compiler", "projection").Build()
}

// GeneratedProjectionEnvironment constructs the runtime roots used by a
// generated projection, preserving the current payload, original request, and
// visible lexical bindings.
func GeneratedProjectionEnvironment(ctx context.Context, input any) map[string]any {
	root := generatedProjectionFields(input)
	environment := make(map[string]any, len(root)+4)
	environment["__root__"] = input
	environment["__state__"] = input
	for name, value := range root {
		if name == "input" || name == "__root__" || name == "__state__" {
			continue
		}
		if _, builtin := compiler.ExpressionBuiltinCollision(name); builtin {
			continue
		}
		environment[name] = value
	}
	if original, bindings, ok := compiler.ExpressionScopeValues(ctx); ok {
		environment["input"] = original
		lexicalNames := make(map[string]struct{}, len(bindings))
		for name, value := range bindings {
			environment[name] = value
			lexicalNames[name] = struct{}{}
		}
		environment["__projection_lexical_names__"] = lexicalNames
	}
	return compiler.MergeSymbolNamespaces(ctx, environment)
}

func generatedProjectionFields(input any) map[string]any {
	if fields, ok := input.(map[string]any); ok {
		return fields
	}
	value := reflect.ValueOf(input)
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return nil
	}
	fields := make(map[string]any, value.NumField()*3)
	typeOf := value.Type()
	for index := range value.NumField() {
		field := typeOf.Field(index)
		if field.PkgPath != "" {
			continue
		}
		name := field.Tag.Get("expr")
		if name == "" {
			name = field.Name
		}
		fieldValue := value.Field(index)
		if !fieldValue.CanInterface() {
			continue
		}
		setGeneratedProjectionField(fields, name, fieldValue.Interface())
		if jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ","); jsonName != "" && jsonName != "-" {
			setGeneratedProjectionField(fields, jsonName, fieldValue.Interface())
		}
		setGeneratedProjectionField(fields, generatedProjectionSnakeCase(name), fieldValue.Interface())
	}
	return fields
}

func setGeneratedProjectionField(fields map[string]any, name string, value any) {
	if name == "" {
		return
	}
	if _, exists := fields[name]; !exists {
		fields[name] = value
	}
}

// GeneratedProjectionLookup reads an identifier from a generated expression
// environment. Missing identifiers follow Flow's nil-valued expression rule.
func GeneratedProjectionLookup(environment map[string]any, name string) any {
	return environment[name]
}

// GeneratedProjectionMember reads a dynamic member or index without compiling
// or interpreting expression source.
func GeneratedProjectionMember(value, property any, optional bool) (any, error) {
	if value == nil {
		if optional {
			return nil, nil
		}
		return nil, errors.New("cannot read a member from nil")
	}
	reflected := reflect.ValueOf(value)
	if name, ok := property.(string); ok && reflected.IsValid() {
		method := reflected.MethodByName(name)
		if method.IsValid() && method.CanInterface() {
			return method.Interface(), nil
		}
	}
	for reflected.Kind() == reflect.Interface || reflected.Kind() == reflect.Pointer {
		if reflected.IsNil() {
			if optional {
				return nil, nil
			}
			return nil, fmt.Errorf("cannot read a member from nil %T", value)
		}
		reflected = reflected.Elem()
	}
	if reflected.Kind() == reflect.Map {
		key, ok := generatedProjectionMapKey(property, reflected.Type().Key())
		if !ok {
			return nil, fmt.Errorf("map key %v is incompatible with %s", property, reflected.Type().Key())
		}
		item := reflected.MapIndex(key)
		if !item.IsValid() {
			return nil, nil
		}
		return item.Interface(), nil
	}
	if reflected.Kind() == reflect.Struct {
		name, ok := property.(string)
		if !ok {
			return nil, fmt.Errorf("struct field name must be a string, got %T", property)
		}
		field := generatedProjectionStructField(reflected, name)
		if !field.IsValid() || !field.CanInterface() {
			return nil, nil
		}
		return field.Interface(), nil
	}
	if reflected.Kind() == reflect.Array || reflected.Kind() == reflect.Slice || reflected.Kind() == reflect.String {
		index, ok := generatedProjectionIndex(property)
		if !ok {
			return nil, fmt.Errorf("sequence index must be an integer, got %T", property)
		}
		if index < 0 || index >= reflected.Len() {
			return nil, nil
		}
		return reflected.Index(index).Interface(), nil
	}
	return nil, fmt.Errorf("cannot read member %v from %T", property, value)
}

func generatedProjectionMapKey(value any, keyType reflect.Type) (reflect.Value, bool) {
	key := reflect.ValueOf(value)
	if !key.IsValid() {
		return reflect.Value{}, false
	}
	if key.Type().AssignableTo(keyType) {
		return key, true
	}
	if key.Type().ConvertibleTo(keyType) && keyType.Kind() == reflect.String && key.Kind() == reflect.String {
		return key.Convert(keyType), true
	}
	return reflect.Value{}, false
}

func generatedProjectionIndex(value any) (int, bool) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return 0, false
	}
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int(reflected.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		index := reflected.Uint()
		if index > uint64(^uint(0)>>1) {
			return 0, false
		}
		return int(index), true
	default:
		return 0, false
	}
}

func generatedProjectionStructField(value reflect.Value, name string) reflect.Value {
	typeOf := value.Type()
	for index := range value.NumField() {
		field := typeOf.Field(index)
		if field.PkgPath != "" {
			continue
		}
		aliases := []string{field.Name, generatedProjectionSnakeCase(field.Name), field.Tag.Get("expr")}
		if jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ","); jsonName != "-" {
			aliases = append(aliases, jsonName)
		}
		for _, alias := range aliases {
			if alias == name {
				return value.Field(index)
			}
		}
	}
	return reflect.Value{}
}

func generatedProjectionSnakeCase(name string) string {
	var out strings.Builder
	for index, current := range name {
		if unicode.IsUpper(current) {
			if index > 0 {
				out.WriteByte('_')
			}
			out.WriteRune(unicode.ToLower(current))
		} else {
			out.WriteRune(current)
		}
	}
	return out.String()
}

// GeneratedProjectionBinary evaluates the arithmetic and comparison operators
// emitted by precompiled projection code.
func GeneratedProjectionBinary(operator string, left, right any) (any, error) {
	if operator == "==" {
		leftNumber, _, leftNumeric := generatedProjectionNumber(left)
		rightNumber, _, rightNumeric := generatedProjectionNumber(right)
		if leftNumeric && rightNumeric {
			return leftNumber == rightNumber, nil
		}
		return reflect.DeepEqual(left, right), nil
	}
	if operator == "!=" {
		leftNumber, _, leftNumeric := generatedProjectionNumber(left)
		rightNumber, _, rightNumeric := generatedProjectionNumber(right)
		if leftNumeric && rightNumeric {
			return leftNumber != rightNumber, nil
		}
		return !reflect.DeepEqual(left, right), nil
	}
	if operator == "in" {
		return generatedProjectionContains(right, left)
	}
	if operator == "+" {
		if leftText, ok := left.(string); ok {
			rightText, rightOK := right.(string)
			if rightOK {
				return leftText + rightText, nil
			}
		}
	}
	if leftText, ok := left.(string); ok {
		if rightText, rightOK := right.(string); rightOK {
			switch operator {
			case "<":
				return leftText < rightText, nil
			case "<=":
				return leftText <= rightText, nil
			case ">":
				return leftText > rightText, nil
			case ">=":
				return leftText >= rightText, nil
			}
		}
	}
	leftNumber, leftInteger, leftOK := generatedProjectionNumber(left)
	rightNumber, rightInteger, rightOK := generatedProjectionNumber(right)
	if !leftOK || !rightOK {
		return nil, fmt.Errorf("operator %q requires numeric operands, got %T and %T", operator, left, right)
	}
	if operator == "<" || operator == "<=" || operator == ">" || operator == ">=" {
		switch operator {
		case "<":
			return leftNumber < rightNumber, nil
		case "<=":
			return leftNumber <= rightNumber, nil
		case ">":
			return leftNumber > rightNumber, nil
		default:
			return leftNumber >= rightNumber, nil
		}
	}
	if leftInteger && rightInteger {
		leftInt, rightInt := int64(leftNumber), int64(rightNumber)
		switch operator {
		case "+":
			return leftInt + rightInt, nil
		case "-":
			return leftInt - rightInt, nil
		case "*":
			return leftInt * rightInt, nil
		case "/":
			if rightInt == 0 {
				return nil, errors.New("division by zero")
			}
			return leftInt / rightInt, nil
		case "%":
			if rightInt == 0 {
				return nil, errors.New("remainder by zero")
			}
			return leftInt % rightInt, nil
		}
	}
	switch operator {
	case "+":
		return leftNumber + rightNumber, nil
	case "-":
		return leftNumber - rightNumber, nil
	case "*":
		return leftNumber * rightNumber, nil
	case "/":
		if rightNumber == 0 {
			return nil, errors.New("division by zero")
		}
		return leftNumber / rightNumber, nil
	case "%":
		if rightNumber == 0 {
			return nil, errors.New("remainder by zero")
		}
		return math.Mod(leftNumber, rightNumber), nil
	default:
		return nil, fmt.Errorf("unsupported generated projection operator %q", operator)
	}
}

func generatedProjectionNumber(value any) (float64, bool, bool) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return 0, false, false
	}
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(reflected.Int()), true, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(reflected.Uint()), true, true
	case reflect.Float32, reflect.Float64:
		return reflected.Convert(reflect.TypeFor[float64]()).Float(), false, true
	default:
		return 0, false, false
	}
}

func generatedProjectionContains(container, item any) (bool, error) {
	if text, ok := container.(string); ok {
		needle, needleOK := item.(string)
		if !needleOK {
			return false, fmt.Errorf("string membership requires a string value, got %T", item)
		}
		return strings.Contains(text, needle), nil
	}
	value := reflect.ValueOf(container)
	if !value.IsValid() || (value.Kind() != reflect.Array && value.Kind() != reflect.Slice) {
		return false, fmt.Errorf("membership requires a string or sequence, got %T", container)
	}
	for index := range value.Len() {
		if reflect.DeepEqual(value.Index(index).Interface(), item) {
			return true, nil
		}
	}
	return false, nil
}

// GeneratedProjectionBool applies Flow's strict boolean rule to logical
// operands in generated projections.
func GeneratedProjectionBool(value any, operator string) (bool, error) {
	condition, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("operator %q requires bool, got %T", operator, value)
	}
	return condition, nil
}

// GeneratedProjectionIndex converts a non-negative integer-like value for a
// generated array index.
func GeneratedProjectionIndex(value any) (int, bool) {
	return generatedProjectionIndex(value)
}

// GeneratedProjectionLen returns the length of a string, array, slice, or map.
func GeneratedProjectionLen(value any) (int, error) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return 0, errors.New("len requires a string, array, slice, or map")
	}
	switch reflected.Kind() {
	case reflect.Array, reflect.Slice, reflect.Map, reflect.String:
		return reflected.Len(), nil
	default:
		return 0, fmt.Errorf("len requires a string, array, slice, or map, got %T", value)
	}
}

// GeneratedProjectionSum sums a numeric sequence and preserves integer results
// when every item is integral.
func GeneratedProjectionSum(value any) (any, error) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() || reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, fmt.Errorf("sum requires a sequence, got %T", value)
	}
	var integerSum int64
	var floatSum float64
	allIntegers := true
	for index := range reflected.Len() {
		item := reflected.Index(index).Interface()
		number, integer, ok := generatedProjectionNumber(item)
		if !ok {
			return nil, fmt.Errorf("sum item %d is not numeric: %T", index, item)
		}
		if integer && allIntegers {
			integerSum += int64(number)
		} else {
			if allIntegers {
				floatSum = float64(integerSum)
				allIntegers = false
			}
			floatSum += number
		}
	}
	if allIntegers {
		return integerSum, nil
	}
	return floatSum, nil
}

// GeneratedProjectionCoalesce implements the null-coalescing operator.
func GeneratedProjectionCoalesce(left, right any) any {
	if left == nil {
		return right
	}
	return left
}

// GeneratedProjectionParseIndex is used only for source-generated static index
// operands and keeps the code generator independent of expression evaluation.
func GeneratedProjectionParseIndex(value string) (int, error) {
	index, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid generated projection index %q: %w", value, err)
	}
	return index, nil
}

// GeneratedProjectionUnary evaluates a supported unary expression operation.
func GeneratedProjectionUnary(operator string, value any) (any, error) {
	switch operator {
	case "!", "not":
		condition, err := GeneratedProjectionCondition(value)
		return !condition, err
	case "-":
		if number, integer, ok := generatedProjectionNumber(value); ok {
			if integer {
				return -int64(number), nil
			}
			return -number, nil
		}
	case "+":
		if _, _, ok := generatedProjectionNumber(value); ok {
			return value, nil
		}
	}
	return nil, fmt.Errorf("unary operator %q does not support %T", operator, value)
}

// GeneratedProjectionCondition applies the strict bool rule used by Flow
// expressions and returns a positioned action error at the projection boundary.
func GeneratedProjectionCondition(value any) (bool, error) {
	condition, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("condition requires bool, got %T", value)
	}
	return condition, nil
}

// GeneratedProjectionStringKey validates dynamic object keys.
func GeneratedProjectionStringKey(value any) (string, error) {
	key, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("projection key must be a string, got %T", value)
	}
	return key, nil
}

// GeneratedProjectionPointer returns the active element or index in collection
// predicates emitted by the projection code generator.
func GeneratedProjectionPointer(environment map[string]any, name string) any {
	if name == "" || name == "#" || name == "value" {
		return environment["__projection_pointer_value__"]
	}
	if name == "index" || name == "index0" {
		return environment["__projection_pointer_index__"]
	}
	return environment["__projection_pointer_"+name]
}

// GeneratedProjectionChildEnvironment preserves outer bindings while changing
// the current payload for a generated collection predicate.
func GeneratedProjectionChildEnvironment(parent map[string]any, item any, index int) map[string]any {
	child := make(map[string]any, len(parent)+4)
	lexical, _ := parent["__projection_lexical_names__"].(map[string]struct{})
	for name, value := range parent {
		if name == "__root__" || name == "__state__" || name == "__projection_pointer_value__" || name == "__projection_pointer_index__" {
			continue
		}
		if _, wasRoot := generatedProjectionFields(parent["__root__"])[name]; wasRoot {
			if _, isLexical := lexical[name]; !isLexical {
				continue
			}
		}
		child[name] = value
	}
	child["__root__"] = item
	child["__state__"] = item
	for name, value := range generatedProjectionFields(item) {
		if _, isLexical := lexical[name]; !isLexical {
			child[name] = value
		}
	}
	child["__projection_lexical_names__"] = lexical
	child["__projection_pointer_value__"] = item
	child["__projection_pointer_index__"] = index
	return child
}

// GeneratedProjectionMap applies a compiled callback to a sequence.
func GeneratedProjectionMap(sequence any, callback func(any, int) (any, error)) ([]any, error) {
	items, err := generatedProjectionItems(sequence)
	if err != nil {
		return nil, err
	}
	result := make([]any, len(items))
	for index, item := range items {
		result[index], err = callback(item, index)
		if err != nil {
			return nil, fmt.Errorf("map item %d: %w", index, err)
		}
	}
	return result, nil
}

// GeneratedProjectionFilter applies a compiled predicate to a sequence.
func GeneratedProjectionFilter(sequence any, callback func(any, int) (any, error)) ([]any, error) {
	items, err := generatedProjectionItems(sequence)
	if err != nil {
		return nil, err
	}
	result := make([]any, 0, len(items))
	for index, item := range items {
		value, callErr := callback(item, index)
		if callErr != nil {
			return nil, fmt.Errorf("filter item %d: %w", index, callErr)
		}
		keep, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("filter item %d predicate returned %T, want bool", index, value)
		}
		if keep {
			result = append(result, item)
		}
	}
	return result, nil
}

// GeneratedProjectionTake returns at most count items from the front of a sequence.
func GeneratedProjectionTake(sequence, count any) ([]any, error) {
	items, err := generatedProjectionItems(sequence)
	if err != nil {
		return nil, err
	}
	limit, ok := generatedProjectionIndex(count)
	if !ok {
		return nil, fmt.Errorf("take count must be an integer, got %T", count)
	}
	if limit < 0 {
		return nil, fmt.Errorf("take count must not be negative: %d", limit)
	}
	if limit < len(items) {
		items = items[:limit]
	}
	return append([]any(nil), items...), nil
}

// GeneratedProjectionSortBy sorts a sequence by a compiled key expression.
func GeneratedProjectionSortBy(sequence any, callback func(any, int) (any, error)) ([]any, error) {
	return GeneratedProjectionSortByDirection(sequence, false, callback)
}

// GeneratedProjectionSortByDirection sorts a sequence by a compiled key
// expression, optionally in descending order.
func GeneratedProjectionSortByDirection(sequence any, descending bool, callback func(any, int) (any, error)) ([]any, error) {
	items, err := generatedProjectionItems(sequence)
	if err != nil {
		return nil, err
	}
	type keyedItem struct {
		item any
		key  any
	}
	keyed := make([]keyedItem, len(items))
	for index, item := range items {
		keyed[index].item = item
		keyed[index].key, err = callback(item, index)
		if err != nil {
			return nil, fmt.Errorf("sortBy item %d: %w", index, err)
		}
	}
	var compareErr error
	sort.SliceStable(keyed, func(left, right int) bool {
		if compareErr != nil {
			return false
		}
		operator := "<"
		if descending {
			operator = ">"
		}
		value, comparisonErr := GeneratedProjectionBinary(operator, keyed[left].key, keyed[right].key)
		if comparisonErr != nil {
			compareErr = comparisonErr
			return false
		}
		less, ok := value.(bool)
		if !ok {
			compareErr = fmt.Errorf("sortBy keys must be comparable, got %T", value)
			return false
		}
		return less
	})
	if compareErr != nil {
		return nil, compareErr
	}
	result := make([]any, len(keyed))
	for index := range keyed {
		result[index] = keyed[index].item
	}
	return result, nil
}

// GeneratedProjectionMerge merges string-keyed objects from left to right.
func GeneratedProjectionMerge(values ...any) (map[string]any, error) {
	result := make(map[string]any)
	for index, value := range values {
		fields := generatedProjectionFields(value)
		if fields == nil {
			return nil, fmt.Errorf("spread item %d must be an object, got %T", index, value)
		}
		for key, item := range fields {
			result[key] = item
		}
	}
	return result, nil
}

func generatedProjectionItems(sequence any) ([]any, error) {
	value := reflect.ValueOf(sequence)
	if !value.IsValid() || value.Kind() != reflect.Array && value.Kind() != reflect.Slice {
		return nil, fmt.Errorf("collection operation requires an array or slice, got %T", sequence)
	}
	items := make([]any, value.Len())
	for index := range value.Len() {
		items[index] = value.Index(index).Interface()
	}
	return items, nil
}
