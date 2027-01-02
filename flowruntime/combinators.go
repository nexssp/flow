package flowruntime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// NewBinding installs a named expression value while preserving the inner
// action's identity. Both source compilation and generated programs use it.
func NewBinding(name string, inner action.AnyAction) action.AnyAction {
	return NewBindingSelection(name, nil, inner)
}

// NewAsMerge wraps inner so its result is stored under name in a copy of
// the (map) request payload, which becomes the next payload; other keys
// are preserved and an existing key under name is overwritten. Errors
// propagate untouched with no merge. The compile-time map-payload
// guarantee is primary (typed analysis requires a map[string]any
// payload); the runtime type check here is a defensive invariant for
// dynamic sections. The payload is never converted: a non-
// map[string]any request is rejected, not reshaped. Cost: exactly one
// shallow map copy per successful call, taken only after the inner
// action succeeds — the error path allocates nothing here. Callers
// must treat payloads as immutable across a step; the merge copies
// rather than mutating the input, and the inner action receives the
// original request (zero-copy until success).
func NewAsMerge(name string, inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			payload, ok := request.(map[string]any)
			if !ok {
				return nil, xerr.Validation(fmt.Sprintf(":as=%s requires a map[string]any payload, got %T; use postfix `as %s` for a typed result", name, request, name))
			}
			output, err := next(ctx, request)
			if err != nil {
				return nil, err
			}
			merged := make(map[string]any, len(payload)+1)
			maps.Copy(merged, payload)
			merged[name] = output
			return merged, nil
		}
	}).Build()
}

// NewBindingSelection is NewBinding with an optional selection plan: when a
// plan is present the step result is slimmed once at bind time and both the
// binding and the flowing payload carry the slimmed value. A nil plan keeps
// the plain zero-copy reference behavior.
func NewBindingSelection(name string, plan *SelectionPlan, inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if !HasExpressionScope(ctx) {
				ctx = WithExpressionScope(ctx, request)
			}
			output, err := next(ctx, request)
			if err != nil {
				MarkExpressionBindingUnavailable(ctx, name)
				return nil, err
			}
			if plan != nil {
				slimmed, selErr := plan.Apply(output)
				if selErr != nil {
					MarkExpressionBindingUnavailable(ctx, name)
					return nil, selErr
				}
				output = slimmed
			}
			if err := BindExpressionValue(ctx, name, output); err != nil {
				return nil, xerr.Validation(err.Error())
			}
			return output, nil
		}
	}).Build()
}

// SelectionFieldPlan is one precomputed selection step: read Old from the
// step result and store it under New in the slimmed value. Index is the
// struct field path for typed struct results (empty for map results, where
// lookup is by Old name).
type SelectionFieldPlan struct {
	New   string
	Old   string
	Index []int
	// Optional marks a field the producer contract declares optional: when
	// a map result omits the key, the slimmed value omits it too instead of
	// erroring. Struct results always carry the field (zero value).
	Optional bool
}

// SelectionPlan applies a binding selection at bind time. It is built once
// at compile/build time; Apply allocates exactly one result map per binding
// execution and otherwise only reads selected fields.
type SelectionPlan struct {
	Fields []SelectionFieldPlan
	// StructType, when set, is the producer struct type the field indexes
	// were resolved against; results of other types fall back to map lookup.
	StructType reflect.Type
}

// Apply builds the slimmed value from a step result. Map results (any
// string-keyed map) are read by key; struct results are read through
// precomputed field indexes, falling back to JSON-name lookup for dynamic
// results without indexes. A missing field is a validation error naming
// the field and listing the available fields.
func (p *SelectionPlan) Apply(output any) (any, error) {
	if p == nil || len(p.Fields) == 0 {
		return output, nil
	}
	slimmed := make(map[string]any, len(p.Fields))
	value := reflect.ValueOf(output)
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil, xerr.Validation("selection: step result is nil; cannot select fields from a nil result")
		}
		value = value.Elem()
	}
	if value.IsValid() && value.Kind() == reflect.Map && value.Type().Key().Kind() == reflect.String {
		return p.applyToMap(value, slimmed)
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return nil, xerr.Validation(fmt.Sprintf("selection: cannot select fields from a %T result; selection requires an object result", output))
	}
	// Precomputed index paths walk struct results with bounds checks and a
	// leaf JSON-name verification: generated plans carry no StructType, so
	// an index landing on a differently-named field of an unrelated struct
	// must fail loudly instead of silently reading the wrong field.
	indexed := len(p.Fields) > 0
	for _, field := range p.Fields {
		if len(field.Index) == 0 {
			indexed = false
			break
		}
	}
	if indexed && (p.StructType == nil || value.Type() == p.StructType) {
		for _, field := range p.Fields {
			fieldValue, landed, ok := valueByIndexVerified(value, field)
			if !ok {
				if landed != "" {
					return nil, xerr.Validation(fmt.Sprintf("selection: struct layout mismatch for field %q (index landed on %q)", field.Old, landed))
				}
				return nil, selectionMissingFieldError(field.Old, value.Type())
			}
			slimmed[field.New] = fieldValue
		}
		return slimmed, nil
	}
	for _, field := range p.Fields {
		fieldValue, found := structFieldByJSONName(value, field.Old)
		if !found {
			return nil, selectionMissingFieldError(field.Old, value.Type())
		}
		slimmed[field.New] = fieldValue
	}
	return slimmed, nil
}

// applyToMap reads selected fields from any string-keyed map value,
// converting the lookup key to the map's key type.
func (p *SelectionPlan) applyToMap(value reflect.Value, slimmed map[string]any) (any, error) {
	for _, field := range p.Fields {
		entry := value.MapIndex(reflect.ValueOf(field.Old).Convert(value.Type().Key()))
		if !entry.IsValid() {
			if field.Optional {
				continue
			}
			return nil, xerr.Validation(fmt.Sprintf("selection: field %q does not exist on the step result (available: %s)", field.Old, joinSelectionMapKeys(value)))
		}
		slimmed[field.New] = entry.Interface()
	}
	return slimmed, nil
}

// valueByIndexVerified walks a precomputed field index path with bounds
// checks and verifies the leaf field's JSON name matches the selected old
// name, so a mismatched runtime struct yields an error instead of silently
// reading an unrelated field (or panicking). On a leaf-name mismatch it
// returns the landed field's JSON name so the caller can report layout
// drift distinctly from a genuinely missing field.
func valueByIndexVerified(value reflect.Value, field SelectionFieldPlan) (fieldValue any, landed string, ok bool) {
	current := value
	var leaf reflect.StructField
	for i, step := range field.Index {
		for current.Kind() == reflect.Pointer {
			if current.IsNil() {
				return nil, "", false
			}
			current = current.Elem()
		}
		if current.Kind() != reflect.Struct || step < 0 || step >= current.Type().NumField() {
			return nil, "", false
		}
		leaf = current.Type().Field(step)
		// Unexported anonymous embedded structs are traversable on
		// intermediate steps (encoding/json promotes their exported
		// fields); the leaf field itself must be exported.
		if !leaf.IsExported() && (!leaf.Anonymous || i == len(field.Index)-1) {
			return nil, "", false
		}
		current = current.Field(step)
	}
	if !current.IsValid() || !current.CanInterface() {
		return nil, "", false
	}
	if landed := jsonFieldName(leaf); landed != field.Old {
		return nil, landed, false
	}
	return current.Interface(), "", true
}

func joinSelectionMapKeys(value reflect.Value) string {
	keys := make([]string, 0, value.Len())
	iter := value.MapRange()
	for iter.Next() {
		keys = append(keys, fmt.Sprintf("%q", iter.Key().String()))
	}
	slices.Sort(keys)
	return "[" + strings.Join(keys, ", ") + "]"
}

func selectionMissingFieldError(field string, structType reflect.Type) error {
	return xerr.Validation(fmt.Sprintf("selection: field %q does not exist on the step result (available: %s)", field, joinSelectionStructFields(structType)))
}

func joinSelectionStructFields(structType reflect.Type) string {
	names := make([]string, 0, structType.NumField())
	for _, field := range discoverJSONFields(structType) {
		names = append(names, fmt.Sprintf("%q", field.name))
	}
	slices.Sort(names)
	return "[" + strings.Join(names, ", ") + "]"
}

// jsonTagName returns the explicit JSON name from the tag, or "" when the
// tag is absent or its name is empty (json:",omitempty").
func jsonTagName(field reflect.StructField) string {
	tag, ok := field.Tag.Lookup("json")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	return name
}

// jsonFieldName returns the JSON-visible name of a struct field, honoring
// `json:"-"` (reported as "-") and `json:"-,"` (the literal name "-"), and
// defaulting to the field name when untagged.
func jsonFieldName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "" {
		return field.Name
	}
	name := tag
	for j := range len(tag) {
		if tag[j] == ',' {
			name = tag[:j]
			break
		}
	}
	if name == "" {
		return field.Name
	}
	return name
}

type discoveredJSONField struct {
	name  string
	index []int
}

// discoverJSONFields lists a struct type's JSON-visible fields with their
// index paths, mirroring encoding/json promotion: anonymous embedded
// structs are searched breadth-first, shallower fields win, and same-depth
// conflicts are dropped (tagged fields win ties). This mirrors the
// compiler's jsonTypeFields discovery so compile-time checks and runtime
// reads always agree.
func discoverJSONFields(structType reflect.Type) []discoveredJSONField {
	candidates := collectJSONFieldCandidates(structType)
	type group struct {
		bestDepth     int
		tagged        *jsonFieldCandidate
		taggedCount   int
		untagged      *jsonFieldCandidate
		untaggedCount int
	}
	groups := make(map[string]*group)
	for i := range candidates {
		c := &candidates[i]
		g, ok := groups[c.name]
		if !ok || c.depth < g.bestDepth {
			g = &group{bestDepth: c.depth}
			groups[c.name] = g
		}
		if c.depth != g.bestDepth {
			continue
		}
		if c.tagged {
			g.tagged, g.taggedCount = c, g.taggedCount+1
		} else {
			g.untagged, g.untaggedCount = c, g.untaggedCount+1
		}
	}
	fields := make([]discoveredJSONField, 0, len(groups))
	emitted := make(map[string]struct{}, len(groups))
	for i := range candidates {
		c := &candidates[i]
		if _, done := emitted[c.name]; done {
			continue
		}
		emitted[c.name] = struct{}{}
		g := groups[c.name]
		var chosen *jsonFieldCandidate
		switch {
		case g.taggedCount == 1:
			chosen = g.tagged
		case g.taggedCount == 0 && g.untaggedCount == 1:
			chosen = g.untagged
		}
		if chosen != nil {
			fields = append(fields, discoveredJSONField{name: chosen.name, index: chosen.index})
		}
	}
	return fields
}

type jsonFieldCandidate struct {
	name   string
	index  []int
	depth  int
	tagged bool
}

// collectJSONFieldCandidates walks structType breadth-first (depth order),
// following anonymous embedded structs, and returns every JSON-visible
// field occurrence before depth/conflict resolution.
func collectJSONFieldCandidates(structType reflect.Type) []jsonFieldCandidate {
	var candidates []jsonFieldCandidate
	seen := make(map[reflect.Type]bool)
	var walk func(current reflect.Type, depth int, prefix []int)
	walk = func(current reflect.Type, depth int, prefix []int) {
		for current.Kind() == reflect.Pointer {
			current = current.Elem()
		}
		if current.Kind() != reflect.Struct || seen[current] {
			return
		}
		seen[current] = true
		defer delete(seen, current)
		for i := range current.NumField() {
			field := current.Field(i)
			if !field.IsExported() && !field.Anonymous {
				continue
			}
			index := append(append([]int(nil), prefix...), i)
			if field.Anonymous {
				embedded := field.Type
				for embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if embedded.Kind() == reflect.Struct {
					// encoding/json promotes only anonymous structs without
					// an explicit JSON name; a tagged embedded struct is a
					// named field, and an unexported tagged one is skipped.
					if tagName := jsonTagName(field); tagName != "" {
						if tagName == "-" && field.Tag.Get("json") == "-" {
							continue
						}
						if !field.IsExported() {
							continue
						}
						// Fall through: emit as a named candidate below.
					} else {
						walk(embedded, depth+1, index)
						continue
					}
				}
			}
			// A tagged anonymous struct reaches here as a named field even
			// when unexported-tagged was skipped above; untagged anonymous
			// non-structs still require an exported field. Valid unexported
			// anonymous structs were already walked or skipped above, so
			// any unexported field here (e.g. embedded myInt) is excluded.
			if !field.IsExported() {
				continue
			}
			name := jsonFieldName(field)
			if name == "-" && field.Tag.Get("json") == "-" {
				continue
			}
			// encoding/json treats an empty tag name (json:",omitempty") as untagged.
			tagged := jsonTagName(field) != ""
			candidates = append(candidates, jsonFieldCandidate{name: name, index: index, depth: depth, tagged: tagged})
		}
	}
	walk(structType, 0, nil)
	return candidates
}

// structFieldByJSONName finds a struct field by its JSON name (tag name or
// exact field name) for dynamic results without a precomputed plan,
// following embedded-struct promotion.
func structFieldByJSONName(value reflect.Value, name string) (any, bool) {
	for _, field := range discoverJSONFields(value.Type()) {
		if field.name != name {
			continue
		}
		current := value
		ok := true
		for _, step := range field.index {
			for current.Kind() == reflect.Pointer {
				if current.IsNil() {
					ok = false
					break
				}
				current = current.Elem()
			}
			if !ok || current.Kind() != reflect.Struct || step < 0 || step >= current.Type().NumField() {
				ok = false
				break
			}
			current = current.Field(step)
		}
		if !ok || !current.IsValid() || !current.CanInterface() {
			return nil, false
		}
		return current.Interface(), true
	}
	return nil, false
}

// NewFallback builds the `||` fallback from two actions already prepared with
// their child expression scopes.
func NewFallback(primary, fallback action.AnyAction) action.AnyAction {
	return action.FirstSuccessAny("fallback", primary, fallback).Build()
}

// NormalizeConditionalCondition accepts named bool types as bool values.
func NormalizeConditionalCondition(inner action.AnyAction) action.AnyAction {
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, input any) (any, error) {
			value, err := next(ctx, input)
			if err != nil {
				return nil, err
			}
			if _, ok := value.(bool); ok {
				return value, nil
			}
			reflected := reflect.ValueOf(value)
			if reflected.IsValid() && reflected.Kind() == reflect.Bool {
				return reflected.Bool(), nil
			}
			return value, nil
		}
	}).Build()
}

// NewIf builds Flow's strict-bool if action. environment and condition preserve
// the source or generated expression-environment behavior; wrapError lets the
// generated runtime attach its source position to condition diagnostics.
func NewIf(
	condition func(context.Context, map[string]any) (any, error),
	environment func(context.Context, any) map[string]any,
	thenBranch, elseBranch action.AnyAction,
	wrapError func(error) error,
) action.AnyAction {
	if wrapError == nil {
		wrapError = func(err error) error { return err }
	}
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		value, evalErr := condition(execCtx, environment(execCtx, input))
		if evalErr != nil {
			return nil, wrapError(xerr.Validation("if: condition evaluation failed", evalErr))
		}
		matched, ok := value.(bool)
		if !ok {
			return nil, wrapError(xerr.Validation(fmt.Sprintf("if: condition must return bool, got %T", value)))
		}
		if matched {
			return action.InvokeAny(execCtx, thenBranch, input)
		}
		if elseBranch == nil {
			return input, nil
		}
		return action.InvokeAny(execCtx, elseBranch, input)
	}).Tag("control", "if").Build()
}

// NewStaticIf builds an if action whose condition is already known true/false.
func NewStaticIf(condition bool, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		if condition {
			return action.InvokeAny(execCtx, thenBranch, input)
		}
		if elseBranch == nil {
			return input, nil
		}
		return action.InvokeAny(execCtx, elseBranch, input)
	}).Tag("control", "if").Build()
}

// NewLoop builds Flow's bounded loop control node. evaluate runs against each
// turn's output; callers supply the source or generated expression evaluator.
func NewLoop(until string, body action.AnyAction, evaluate func(context.Context, any) (any, error)) action.AnyAction {
	return action.New("loop", func(runCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(runCtx) {
			runCtx = WithExpressionScope(runCtx, input)
		}
		current := input
		for turn := 1; turn <= 15; turn++ {
			if err := runCtx.Err(); err != nil {
				return nil, err
			}
			iterationCtx := WithChildExpressionScope(runCtx)
			output, runErr := action.InvokeAny(iterationCtx, body, current)
			if runErr != nil {
				return nil, runErr
			}
			value, evalErr := evaluate(runCtx, output)
			if evalErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q failed on turn %d", until, turn), evalErr)
			}
			satisfied, ok := value.(bool)
			if !ok {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q returned %T, want bool on turn %d", until, value, turn))
			}
			if satisfied {
				return output, nil
			}
			current = output
		}
		return nil, xerr.Timeout("loop [loop]: exceeded 15 turns")
	}).Tag("loop", "dynamic").Build()
}

// NewLet evaluates a Flow let binding in the current expression scope and
// passes the current payload through unchanged.
func NewLet(name string, evaluate func(context.Context, any) (any, error)) action.AnyAction {
	return action.New("let.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(execCtx) {
			execCtx = WithExpressionScope(execCtx, input)
		}
		value, evalErr := evaluate(execCtx, input)
		if evalErr != nil {
			return nil, xerr.Validation(fmt.Sprintf("let: cannot evaluate binding %q", name), evalErr)
		}
		if bindErr := BindExpressionValue(execCtx, name, value); bindErr != nil {
			return nil, xerr.Validation("let: " + bindErr.Error())
		}
		return input, nil
	}).Tag("control", "let").Build()
}

// NewAssert builds the shared assert(condition, message) guard. The environment
// builder and expression evaluators let source and generated modes keep their
// own compiled-expression and CLI-environment semantics.
func NewAssert(
	conditionSource,
	staticMessage,
	messageExpressionSource string,
	environment func(context.Context, any) map[string]any,
	condition func(context.Context, map[string]any) (any, error),
	message func(context.Context, map[string]any) (any, error),
) action.AnyAction {
	return action.New("assert", func(runCtx context.Context, input any) (any, error) {
		if !HasExpressionScope(runCtx) {
			runCtx = WithExpressionScope(runCtx, input)
		}
		env := environment(runCtx, input)
		var (
			value   any
			evalErr error
		)
		if condition == nil {
			evalErr = errors.New("generated assert has no condition evaluator")
		} else {
			value, evalErr = condition(runCtx, env)
		}
		passed, ok := value.(bool)
		if evalErr == nil && ok && passed {
			return input, nil
		}
		var failure string
		switch {
		case evalErr != nil:
			failure = fmt.Sprintf("condition %q could not be evaluated: %v", conditionSource, evalErr)
		case !ok:
			failure = fmt.Sprintf("condition %q returned %T, want bool", conditionSource, value)
		default:
			failure = fmt.Sprintf("condition %q evaluated false", conditionSource)
		}
		if staticMessage != "" {
			return nil, xerr.Validation(staticMessage)
		}
		if message != nil {
			messageValue, messageErr := message(runCtx, env)
			if messageErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q could not be evaluated: %v", failure, messageExpressionSource, messageErr), messageErr)
			}
			text, isString := messageValue.(string)
			if !isString {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q returned %T, want string", failure, messageExpressionSource, messageValue))
			}
			if text != "" {
				return nil, xerr.Validation(text)
			}
		}
		return nil, xerr.Validation("assert: " + failure)
	}).Tag("guard", "assert").Build()
}

// ErrorGuardCase is one ordered error-recovery arm.
type ErrorGuardCase struct {
	Kind   xerr.Kind
	Else   bool
	Action action.AnyAction
}

// NewErrorGuard builds the shared `? on_error` recovery guard. terminal and
// environment callbacks keep the on_error runtime in its owning extension.
func NewErrorGuard(
	protected action.AnyAction,
	cases []ErrorGuardCase,
	terminal func(context.Context, error) error,
	environment func(any, error) map[string]any,
) action.AnyAction {
	lowered := append([]ErrorGuardCase(nil), cases...)
	return action.CatchAny("on_error.guard", protected, func(ctx context.Context, request any, primaryErr error) (any, error) {
		if terminalErr := terminal(ctx, primaryErr); terminalErr != nil {
			return nil, terminalErr
		}
		kind := xerr.From(primaryErr).Kind
		var selected *ErrorGuardCase
		for index := range lowered {
			if lowered[index].Else || lowered[index].Kind == kind {
				selected = &lowered[index]
				break
			}
		}
		if selected == nil {
			return nil, primaryErr
		}
		if selected.Action == nil {
			return nil, errors.New("on_error: recovery expression has no generated action")
		}
		handlerInput := environment(request, primaryErr)
		result, handlerErr := action.InvokeAny(ctx, selected.Action, handlerInput)
		if handlerErr != nil {
			return nil, fmt.Errorf("on_error recovery handler failed: %w", errors.Join(primaryErr, handlerErr))
		}
		return result, nil
	}).Tag("error", "recovery").Build()
}

// MatchCase is one ordered match arm. Evaluate is nil for default arms.
type MatchCase struct {
	Evaluate func(context.Context, map[string]any) (any, error)
	Default  bool
	Action   action.AnyAction
}

// NewMatch evaluates ordered match arms. The environment and subject callbacks
// preserve source and generated expression environment behavior.
func NewMatch(
	environment func(context.Context, any) map[string]any,
	subject func(context.Context, any, map[string]any) (any, error),
	cases []MatchCase,
) action.AnyAction {
	return action.New("match.evaluate", func(execCtx context.Context, input any) (any, error) {
		env := environment(execCtx, input)
		if subject != nil {
			subjectValue, err := subject(execCtx, input, env)
			if err != nil {
				return nil, err
			}
			env["__match_subject__"] = subjectValue
		}
		for index := range cases {
			current := &cases[index]
			if current.Default {
				if current.Action == nil {
					return nil, errors.New("generated match default arm has no body")
				}
				return action.InvokeAny(execCtx, current.Action, input)
			}
			if current.Evaluate == nil {
				continue
			}
			value, err := current.Evaluate(execCtx, env)
			if err != nil {
				continue
			}
			matched, ok := value.(bool)
			if !ok || !matched {
				continue
			}
			if current.Action == nil {
				return nil, errors.New("generated match arm has no body")
			}
			return action.InvokeAny(execCtx, current.Action, input)
		}
		return input, nil
	}).Tag("control", "match").Build()
}
