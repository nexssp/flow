package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"

	exprruntime "github.com/expr-lang/expr/vm/runtime"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/lru"
)

// GeneratedProjectionSpread merges projection spread sources in source order,
// with later maps overriding earlier keys.
func GeneratedProjectionSpread(values ...any) (map[string]any, error) {
	out := make(map[string]any, len(values)*4)
	for _, value := range values {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("projection: spread source must be an object (got %T)", value)
		}
		maps.Copy(out, object)
	}
	return out, nil
}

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
	referencedBindings ...string,
) action.AnyAction {
	return NewGeneratedProjectionWithFunctions(position, bindings, nil, evaluate, referencedBindings...)
}

// NewGeneratedProjectionWithFunctions evaluates direct Go emitted from a
// projection AST and its source-local @func declarations.
func NewGeneratedProjectionWithFunctions(
	position GeneratedPosition,
	bindings []GeneratedProjectionBinding,
	functions map[string]GeneratedProjectionFunction,
	evaluate func(map[string]any) (any, error),
	referencedBindings ...string,
) action.AnyAction {
	return NewGeneratedProjectionWithFunctionsAndValues(position, bindings, functions, nil, evaluate, referencedBindings...)
}

// NewGeneratedProjectionWithFunctionsAndValues additionally installs lazily
// invoked Flow value actions under the placeholder names left in the composed
// projection source.
func NewGeneratedProjectionWithFunctionsAndValues(
	position GeneratedPosition,
	bindings []GeneratedProjectionBinding,
	functions map[string]GeneratedProjectionFunction,
	flowValues map[string]action.AnyAction,
	evaluate func(map[string]any) (any, error),
	referencedBindings ...string,
) action.AnyAction {
	return action.New("projection.project", func(ctx context.Context, input any) (result any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				result = nil
				err = newGeneratedActionError(position, fmt.Errorf("generated projection evaluation failed: %v", recovered))
			}
		}()
		if evaluate == nil {
			return nil, newGeneratedActionError(position, errors.New("generated projection has no evaluator"))
		}
		environment, err := generatedProjectionEnvironment(ctx, input, referencedBindings)
		if err != nil {
			return nil, newGeneratedActionError(position, err)
		}
		for _, binding := range bindings {
			if binding.Action == nil {
				return nil, newGeneratedActionError(position, fmt.Errorf("generated projection binding %q has no action", binding.Name))
			}
			value, invokeErr := action.InvokeAny(ctx, binding.Action, input)
			if invokeErr != nil {
				return nil, newGeneratedActionError(position, fmt.Errorf("projection binding %q: %w", binding.Name, invokeErr))
			}
			// The environment is freshly allocated for this evaluation, so
			// binding actions can update it in place without cloning per binding.
			GeneratedProjectionBindMutable(environment, binding.Name, value)
		}
		environment[generatedProjectionBudgetKey] = newGeneratedProjectionBudget(ctx)
		if len(functions) > 0 {
			environment[generatedProjectionFunctionsKey] = functions
		}
		for name, flowAction := range flowValues {
			if flowAction == nil {
				continue
			}
			captured := flowAction
			environment[name] = func(_ context.Context, value any) (any, error) {
				return action.InvokeAny(ctx, captured, value)
			}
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
	environment, err := generatedProjectionEnvironment(ctx, input, nil)
	if err != nil {
		return nil
	}
	return environment
}

func generatedProjectionEnvironment(ctx context.Context, input any, referencedBindings []string) (map[string]any, error) {
	root := generatedProjectionFields(input)
	environment := make(map[string]any, len(root)+4)
	environment[compiler.ExpressionRootName] = input
	environment[compiler.ExpressionStateName] = input
	environment = MergeGeneratedCLIEnvironment(ctx, environment)
	for name, value := range root {
		if name == compiler.ExpressionInputName || name == compiler.ExpressionRootName || name == compiler.ExpressionStateName {
			continue
		}
		if _, builtin := compiler.ExpressionBuiltinCollision(name); builtin {
			continue
		}
		environment[name] = value
	}
	var bindings map[string]any
	if original, scopeBindings, ok := compiler.ExpressionScopeValues(ctx); ok {
		bindings = scopeBindings
		environment[compiler.ExpressionInputName] = original
		if len(scopeBindings) > 0 {
			lexicalNames := make(map[string]struct{}, len(scopeBindings))
			for name, value := range scopeBindings {
				environment[name] = value
				lexicalNames[name] = struct{}{}
			}
			environment["__projection_lexical_names__"] = lexicalNames
		}
	}
	if err := checkGeneratedProjectionBindings(ctx, root, bindings, referencedBindings); err != nil {
		return nil, err
	}
	return compiler.MergeSymbolNamespaces(ctx, environment), nil
}

func checkGeneratedProjectionBindings(ctx context.Context, root, bindings map[string]any, referencedBindings []string) error {
	if len(referencedBindings) == 0 {
		return nil
	}
	var unavailable map[string]struct{}
	for _, name := range compiler.ExpressionUnavailableBindingNames(ctx) {
		if _, available := bindings[name]; available {
			continue
		}
		if unavailable == nil {
			unavailable = make(map[string]struct{})
		}
		unavailable[name] = struct{}{}
	}
	for _, name := range referencedBindings {
		if _, missing := unavailable[name]; missing {
			return xerr.Validation(fmt.Sprintf("pipeline binding %q is unavailable because its action failed", name))
		}
	}
	pipelineInputs := compiler.ExpressionPipelineInputBindingNames(ctx)
	for _, name := range referencedBindings {
		if _, bound := bindings[name]; !bound {
			continue
		}
		if _, isPipelineInput := pipelineInputs[name]; isPipelineInput {
			continue
		}
		if name == compiler.ExpressionInputName || name == compiler.ExpressionRootName || name == compiler.ExpressionStateName {
			continue
		}
		if _, builtin := compiler.ExpressionBuiltinCollision(name); builtin {
			continue
		}
		if !generatedProjectionRootHasField(root, name) {
			continue
		}
		return xerr.Conflict(fmt.Sprintf(
			"projection: ambiguous bare identifier %q: the runtime input has a field with the same name as pipeline %#q binding; use %#q for the current input field or %#q for the original request, or rename the binding (for example, %#q). The projection was not evaluated",
			name,
			"as "+name,
			"."+name,
			"input."+name,
			name+"_binding",
		))
	}
	return nil
}

func generatedProjectionRootHasField(root map[string]any, name string) bool {
	if _, exists := root[name]; exists {
		return true
	}
	for key := range root {
		if compiler.SnakeCase(key) == name {
			return true
		}
	}
	return false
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
	declared := compiler.ExpressionStructFields(value.Type())
	fields := make(map[string]any, len(declared)*3)
	for _, aliases := range []func(compiler.ExpressionField) []string{
		compiler.ExpressionField.PrimaryAliases,
		compiler.ExpressionField.SnakeAliases,
	} {
		for index := range declared {
			fieldValue, ok := compiler.ExpressionFieldValue(value, declared[index].Index)
			if !ok || !fieldValue.CanInterface() {
				continue
			}
			for _, alias := range aliases(declared[index]) {
				setGeneratedProjectionField(fields, alias, fieldValue.Interface())
			}
		}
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

// GeneratedProjectionString applies expr's string() builtin to a generated
// expression value.
func GeneratedProjectionString(value any) string {
	return fmt.Sprintf("%v", value)
}

// GeneratedProjectionType mirrors expr-lang's type() builtin on a generated
// projection value.
func GeneratedProjectionType(value any) string {
	if value == nil {
		return "nil"
	}
	reflected := reflect.ValueOf(value)
	typeOf := reflected.Type()
	if typeOf.Name() != "" && typeOf.PkgPath() != "" {
		return typeOf.PkgPath() + "." + typeOf.Name()
	}
	switch typeOf.Kind() {
	case reflect.Invalid:
		return "invalid"
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "int"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "uint"
	case reflect.Float32, reflect.Float64:
		return "float"
	case reflect.String:
		return "string"
	case reflect.Array, reflect.Slice:
		return "array"
	case reflect.Map:
		return "map"
	case reflect.Func:
		return "func"
	case reflect.Struct:
		return "struct"
	case reflect.Uintptr, reflect.Complex64, reflect.Complex128, reflect.Chan,
		reflect.Interface, reflect.Pointer, reflect.UnsafePointer:
		return "unknown"
	default:
		return "unknown"
	}
}

// GeneratedProjectionIsNil reports whether a generated value is nil, including
// a typed nil pointer, slice, or map.
func GeneratedProjectionIsNil(value any) bool {
	return exprruntime.IsNil(value)
}

// GeneratedProjectionValue returns a non-erroring generated expression result
// without introducing a nested closure at the expression node.
func GeneratedProjectionValue(value any) (any, error) {
	return value, nil
}

// GeneratedProjectionMember reads a dynamic member or index without compiling
// or interpreting expression source.
func GeneratedProjectionMember(value, property any, optional bool) (any, error) {
	if value == nil {
		if optional {
			return nil, nil //nolint:nilnil // Optional access has a valid nil-valued expression result.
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
				return nil, nil //nolint:nilnil // Optional access has a valid nil-valued expression result.
			}
			return nil, fmt.Errorf("cannot read a member from nil %T", value)
		}
		reflected = reflected.Elem()
	}
	if reflected.Kind() == reflect.Map {
		return generatedProjectionMapMember(reflected, property)
	}
	if reflected.Kind() == reflect.Struct {
		return generatedProjectionStructMember(reflected, property)
	}
	if reflected.Kind() == reflect.Array || reflected.Kind() == reflect.Slice || reflected.Kind() == reflect.String {
		return generatedProjectionSequenceMember(reflected, property)
	}
	return nil, fmt.Errorf("cannot read member %v from %T", property, value)
}

func generatedProjectionMapMember(value reflect.Value, property any) (any, error) {
	key, ok := generatedProjectionMapKey(property, value.Type().Key())
	if !ok {
		return nil, fmt.Errorf("map key %v is incompatible with %s", property, value.Type().Key())
	}
	item := value.MapIndex(key)
	if !item.IsValid() {
		return nil, nil //nolint:nilnil // A missing map member evaluates to nil in Flow.
	}
	return item.Interface(), nil
}

func generatedProjectionStructMember(value reflect.Value, property any) (any, error) {
	name, ok := property.(string)
	if !ok {
		return nil, fmt.Errorf("struct field name must be a string, got %T", property)
	}
	field := generatedProjectionStructField(value, name)
	if !field.IsValid() || !field.CanInterface() {
		return nil, nil //nolint:nilnil // A missing struct member evaluates to nil in Flow.
	}
	return field.Interface(), nil
}

func generatedProjectionSequenceMember(value reflect.Value, property any) (any, error) {
	index, ok := generatedProjectionIndex(property)
	if !ok {
		return nil, fmt.Errorf("sequence index must be an integer, got %T", property)
	}
	if index < 0 || index >= value.Len() {
		return nil, nil //nolint:nilnil // An out-of-range optional member evaluates to nil in Flow.
	}
	return value.Index(index).Interface(), nil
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
	if reflected := reflect.ValueOf(value); reflected.IsValid() && reflected.Kind() == reflect.Uintptr {
		return 0, false
	}
	integer, ok := generatedToInt64(value)
	if !ok || int64(int(integer)) != integer {
		return 0, false
	}
	return int(integer), true
}

// generatedToInt64 converts any Go integer value, rejecting values that do not
// fit in int64. Callers layer their own float or uintptr policy on top.
func generatedToInt64(value any) (int64, bool) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return 0, false
	}
	//nolint:exhaustive // Every non-integer kind is rejected by the default branch.
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return reflected.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		unsigned := reflected.Uint()
		if unsigned > math.MaxInt64 {
			return 0, false
		}
		return int64(unsigned), true
	default:
		return 0, false
	}
}

func generatedProjectionStructField(value reflect.Value, name string) reflect.Value {
	return compiler.ExpressionStructField(value, name)
}

// GeneratedProjectionBinary evaluates the arithmetic and comparison operators
func GeneratedProjectionBinary(operator string, left, right any) (any, error) {
	if value, ok := generatedProjectionCompare(operator, left, right); ok {
		return value, nil
	}
	if value, ok := generatedProjectionArithmetic(operator, left, right); ok {
		return value, nil
	}
	switch operator {
	case "in":
		return exprruntime.In(left, right), nil
	case "matches":
		return generatedProjectionMatches(left, right)
	case "contains", "startsWith", "endsWith":
		return generatedProjectionStringBinary(operator, left, right)
	case "..":
		return GeneratedProjectionMeter(nil).Range(left, right)
	default:
		return nil, fmt.Errorf("unsupported generated projection operator %q", operator)
	}
}

func generatedProjectionCompare(operator string, left, right any) (any, bool) {
	switch operator {
	case "==":
		return exprruntime.Equal(left, right), true
	case "!=":
		return !exprruntime.Equal(left, right), true
	case "<":
		return exprruntime.Less(left, right), true
	case "<=":
		return exprruntime.LessOrEqual(left, right), true
	case ">":
		return exprruntime.More(left, right), true
	case ">=":
		return exprruntime.MoreOrEqual(left, right), true
	default:
		return nil, false
	}
}

func generatedProjectionArithmetic(operator string, left, right any) (any, bool) {
	switch operator {
	case "+":
		return exprruntime.Add(left, right), true
	case "-":
		return exprruntime.Subtract(left, right), true
	case "*":
		return exprruntime.Multiply(left, right), true
	case "/":
		return exprruntime.Divide(left, right), true
	case "%":
		return exprruntime.Modulo(left, right), true
	case "**", "^":
		return exprruntime.Exponent(left, right), true
	default:
		return nil, false
	}
}

func generatedProjectionStringBinary(operator string, left, right any) (any, error) {
	if exprruntime.IsNil(left) || exprruntime.IsNil(right) {
		return false, nil
	}
	text, ok := left.(string)
	if !ok {
		return nil, fmt.Errorf("operator %q requires a string left operand, got %T", operator, left)
	}
	needle, ok := right.(string)
	if !ok {
		return nil, fmt.Errorf("operator %q requires a string right operand, got %T", operator, right)
	}
	switch operator {
	case "contains":
		return strings.Contains(text, needle), nil
	case "startsWith":
		return strings.HasPrefix(text, needle), nil
	case "endsWith":
		return strings.HasSuffix(text, needle), nil
	default:
		return nil, fmt.Errorf("unsupported generated projection string operator %q", operator)
	}
}

func generatedProjectionMatches(value, pattern any) (bool, error) {
	if exprruntime.IsNil(value) || exprruntime.IsNil(pattern) {
		return false, nil
	}
	patternText, ok := pattern.(string)
	if !ok {
		return false, fmt.Errorf("matches requires a string pattern, got %T", pattern)
	}
	var matched bool
	regex, err := generatedProjectionRegexp(patternText)
	if err != nil {
		return false, err
	}
	switch text := value.(type) {
	case string:
		matched = regex.MatchString(text)
	case []byte:
		matched = regex.Match(text)
	default:
		return false, fmt.Errorf("matches is not defined for %T", value)
	}
	return matched, nil
}

const maxCachedProjectionRegexes = 256

var projectionRegexCache = lru.New[string, *regexp.Regexp](maxCachedProjectionRegexes)

func generatedProjectionRegexp(pattern string) (*regexp.Regexp, error) {
	if compiled, ok := projectionRegexCache.Get(pattern); ok {
		return compiled, nil
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	projectionRegexCache.Put(pattern, compiled)
	return compiled, nil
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
	case reflect.Invalid, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.Chan, reflect.Func,
		reflect.Interface, reflect.Pointer, reflect.Struct, reflect.UnsafePointer:
		return 0, fmt.Errorf("len requires a string, array, slice, or map, got %T", value)
	}
	return 0, fmt.Errorf("len requires a string, array, slice, or map, got %T", value)
}

// GeneratedProjectionSum uses expr's accumulator semantics for generated sums.
func GeneratedProjectionSum(value any) (any, error) {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() || reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, fmt.Errorf("sum requires a sequence, got %T", value)
	}
	var result any = 0
	for index := range reflected.Len() {
		item := reflected.Index(index).Interface()
		result = exprruntime.Add(result, item)
	}
	return result, nil
}

// GeneratedProjectionUnary evaluates unary operators with expr-compatible
// numeric semantics.
func GeneratedProjectionUnary(operator string, value any) (any, error) {
	switch operator {
	case "!", "not":
		condition, err := GeneratedProjectionCondition(value)
		return !condition, err
	case "-":
		return exprruntime.Negate(value), nil
	case "+":
		if generatedProjectionIsNumber(value) {
			return value, nil
		}
	}
	return nil, fmt.Errorf("unary operator %q does not support %T", operator, value)
}

func generatedProjectionIsNumber(value any) bool {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return false
	}
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	case reflect.Invalid, reflect.Bool, reflect.Uintptr, reflect.Complex64, reflect.Complex128,
		reflect.Array, reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer,
		reflect.Slice, reflect.String, reflect.Struct, reflect.UnsafePointer:
		return false
	}
	return false
}

// GeneratedProjectionBind returns a child expression environment containing a
// local binding and its lexical-name marker for nested callbacks.
func GeneratedProjectionBind(environment map[string]any, name string, value any) map[string]any {
	child := make(map[string]any, len(environment)+1)
	maps.Copy(child, environment)
	lexical, _ := environment["__projection_lexical_names__"].(map[string]struct{})
	if _, exists := lexical[name]; !exists {
		if lexical == nil {
			lexical = make(map[string]struct{}, 1)
		} else {
			lexical = maps.Clone(lexical)
		}
		lexical[name] = struct{}{}
	}
	child[name] = value
	child["__projection_lexical_names__"] = lexical
	return child
}

// GeneratedProjectionBindMutable adds a local binding to an environment map
// already owned by a generated let sequence. It avoids copying the environment
// once per declaration while still cloning any shared lexical-name set.
func GeneratedProjectionBindMutable(environment map[string]any, name string, value any) {
	environment[name] = value
	lexical, _ := environment["__projection_lexical_names__"].(map[string]struct{})
	if _, exists := lexical[name]; exists {
		return
	}
	if lexical == nil {
		lexical = make(map[string]struct{}, 1)
	} else {
		lexical = maps.Clone(lexical)
	}
	lexical[name] = struct{}{}
	environment["__projection_lexical_names__"] = lexical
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
	return GeneratedProjectionChildEnvironmentWithRootFields(parent, item, index, GeneratedProjectionRootFields(parent))
}

// GeneratedProjectionRootFields returns the parent root field set that remains
// stable while a generated collection callback iterates.
func GeneratedProjectionRootFields(parent map[string]any) map[string]any {
	return generatedProjectionFields(parent[compiler.ExpressionRootName])
}

// GeneratedProjectionChildEnvironmentWithRootFields is the allocation-aware
// form for generated callbacks that reuse the parent root field set across a
// collection.
func GeneratedProjectionChildEnvironmentWithRootFields(
	parent map[string]any,
	item any,
	index int,
	rootFields map[string]any,
) map[string]any {
	child := make(map[string]any, len(parent)+4)
	lexical, _ := parent["__projection_lexical_names__"].(map[string]struct{})
	for name, value := range parent {
		if name == compiler.ExpressionRootName || name == compiler.ExpressionStateName || name == "__projection_pointer_value__" || name == "__projection_pointer_index__" {
			continue
		}
		if _, wasRoot := rootFields[name]; wasRoot {
			if _, isLexical := lexical[name]; !isLexical {
				continue
			}
		}
		child[name] = value
	}
	child[compiler.ExpressionRootName] = item
	child[compiler.ExpressionStateName] = item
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
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return nil, err
	}
	result := make([]any, items.Len())
	for index := range items.Len() {
		item := items.At(index)
		result[index], err = callback(item, index)
		if err != nil {
			return nil, fmt.Errorf("map item %d: %w", index, err)
		}
	}
	return result, nil
}

// GeneratedProjectionFilter applies a compiled predicate to a sequence.
func GeneratedProjectionFilter(sequence any, callback func(any, int) (any, error)) ([]any, error) {
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return nil, err
	}
	result := make([]any, 0, items.Len())
	for index := range items.Len() {
		item := items.At(index)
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

// GeneratedProjectionUniq preserves first-seen order and Expr equality
// semantics for generated projection expressions.
func GeneratedProjectionUniq(sequence any) ([]any, error) {
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return nil, err
	}
	result := make([]any, 0, items.Len())
	seenScalars := make(map[any]struct{})
	for index := range items.Len() {
		item := items.At(index)
		switch item.(type) {
		case nil, string, bool:
			if _, duplicate := seenScalars[item]; duplicate {
				continue
			}
			seenScalars[item] = struct{}{}
			result = append(result, item)
			continue
		}
		duplicate := false
		for _, existing := range result {
			if exprruntime.Equal(existing, item) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			result = append(result, item)
		}
	}
	return result, nil
}

type generatedProjectionPredicateMode uint8

const (
	generatedProjectionPredicateAll generatedProjectionPredicateMode = iota
	generatedProjectionPredicateAny
	generatedProjectionPredicateNone
	generatedProjectionPredicateOne
)

// GeneratedProjectionAll reports whether every sequence item satisfies the
// compiled predicate.
func GeneratedProjectionAll(sequence any, callback func(any, int) (any, error)) (bool, error) {
	return generatedProjectionPredicate(generatedProjectionPredicateAll, "all", sequence, callback)
}

// GeneratedProjectionAny reports whether at least one sequence item satisfies
// the compiled predicate.
func GeneratedProjectionAny(sequence any, callback func(any, int) (any, error)) (bool, error) {
	return generatedProjectionPredicate(generatedProjectionPredicateAny, "any", sequence, callback)
}

// GeneratedProjectionNone reports whether no sequence item satisfies the
// compiled predicate.
func GeneratedProjectionNone(sequence any, callback func(any, int) (any, error)) (bool, error) {
	return generatedProjectionPredicate(generatedProjectionPredicateNone, "none", sequence, callback)
}

// GeneratedProjectionOne reports whether exactly one sequence item satisfies
// the compiled predicate.
func GeneratedProjectionOne(sequence any, callback func(any, int) (any, error)) (bool, error) {
	return generatedProjectionPredicate(generatedProjectionPredicateOne, "one", sequence, callback)
}

func generatedProjectionPredicate(mode generatedProjectionPredicateMode, name string, sequence any, callback func(any, int) (any, error)) (bool, error) {
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return false, err
	}
	matches := 0
	for index := range items.Len() {
		item := items.At(index)
		value, callErr := callback(item, index)
		if callErr != nil {
			return false, fmt.Errorf("%s item %d: %w", name, index, callErr)
		}
		matched, ok := value.(bool)
		if !ok {
			return false, fmt.Errorf("%s item %d predicate returned %T, want bool", name, index, value)
		}
		switch mode {
		case generatedProjectionPredicateAll:
			if !matched {
				return false, nil
			}
		case generatedProjectionPredicateAny:
			if matched {
				return true, nil
			}
		case generatedProjectionPredicateNone:
			if matched {
				return false, nil
			}
		case generatedProjectionPredicateOne:
			if matched {
				matches++
				if matches > 1 {
					return false, nil
				}
			}
		}
	}
	switch mode {
	case generatedProjectionPredicateAll, generatedProjectionPredicateNone:
		return true, nil
	case generatedProjectionPredicateAny:
		return false, nil
	case generatedProjectionPredicateOne:
		return matches == 1, nil
	default:
		return false, nil
	}
}

// GeneratedProjectionTake returns at most count items from the front of a sequence.
func GeneratedProjectionTake(sequence, count any) ([]any, error) {
	items, err := generatedProjectionSequenceOf(sequence)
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
	if limit > items.Len() {
		limit = items.Len()
	}
	result := make([]any, limit)
	for index := range limit {
		result[index] = items.At(index)
	}
	return result, nil
}

// GeneratedProjectionSortByDirection sorts a sequence by a compiled key
// expression, optionally in descending order.
func GeneratedProjectionSortByDirection(sequence any, descending bool, callback func(any, int) (any, error)) ([]any, error) {
	items, err := generatedProjectionSequenceOf(sequence)
	if err != nil {
		return nil, err
	}
	type keyedItem struct {
		item any
		key  any
	}
	keyed := make([]keyedItem, items.Len())
	for index := range items.Len() {
		item := items.At(index)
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
		maps.Copy(result, fields)
	}
	return result, nil
}

type generatedProjectionSequence struct {
	values    []any
	reflected reflect.Value
	length    int
}

func generatedProjectionSequenceOf(sequence any) (generatedProjectionSequence, error) {
	if values, ok := sequence.([]any); ok {
		return generatedProjectionSequence{values: values, length: len(values)}, nil
	}
	value := reflect.ValueOf(sequence)
	if !value.IsValid() || value.Kind() != reflect.Array && value.Kind() != reflect.Slice {
		return generatedProjectionSequence{}, fmt.Errorf("collection operation requires an array or slice, got %T", sequence)
	}
	return generatedProjectionSequence{reflected: value, length: value.Len()}, nil
}

func (sequence generatedProjectionSequence) Len() int {
	return sequence.length
}

func (sequence generatedProjectionSequence) At(index int) any {
	if sequence.values != nil {
		return sequence.values[index]
	}
	return sequence.reflected.Index(index).Interface()
}
