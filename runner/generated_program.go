package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"strings"

	exprruntime "github.com/expr-lang/expr/vm/runtime"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/observe"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/compiler/secret"
	flowevents "github.com/nexssp/flow/extensions/events"
	onerruntime "github.com/nexssp/flow/extensions/on_error/runtime"
)

var generatedJournalKey = xctx.NewKey[action.Journal]("flow.runner.generated-journal")

// ErrPrecompiledRuntimeCompilation is returned when a generated executable
// requests a Flow child pipeline that was not compiled into its Kernel graph.
var ErrPrecompiledRuntimeCompilation = errors.New("runner: runtime Flow pipeline compilation is unavailable in a precompiled executable; compile child pipelines into the build-time source or use the source runner")

type generatedPipelineCompiler struct{}

func (generatedPipelineCompiler) CompilePipeline(string) (action.Executable, error) {
	return nil, ErrPrecompiledRuntimeCompilation
}

func withGeneratedExecutionContext(ctx context.Context, cfg GeneratedConfig, resolver compiler.CapabilityResolver, meta map[string]any) context.Context {
	ctx = compiler.WithExpressionMemoryBudget(ctx, cfg.ExpressionMemoryBudget)
	if compiler.IsStrictConfig(meta) {
		ctx = compiler.WithStrict(ctx)
	}
	if cfg.secretScrubber != nil {
		ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	}
	ctx = contracts.WithCompiler(ctx, generatedPipelineCompiler{})
	ctx = contracts.WithActionResolver(ctx, resolver)
	ctx = flowevents.InstallPublisher(ctx, meta, cfg.EventSpecs)
	return contracts.WithFileResolver(ctx, cfg.FileResolver)
}

// NewGeneratedAction creates a static Kernel leaf that resolves its runtime
// capability through the normal per-execution resolver. It does not parse or
// compile Flow source.
func NewGeneratedAction(name string, position GeneratedPosition) action.AnyAction {
	return newGeneratedAction(name, position, nil)
}

// NewGeneratedEmptyProgram represents a declaration-only generated source.
// Source compilation accepts such files, but running them reports that no
// executable Flow expression remained.
func NewGeneratedEmptyProgram() action.AnyAction {
	return action.New("flow.generated.empty", func(context.Context, any) (any, error) {
		return nil, xerr.BadRequest("compile: no runnable Flow expression remained after preprocessing. A declaration such as @pipeline NAME defines a reusable action but does not execute it; add a top-level call such as `{} -> pipeline.NAME`.")
	}).Build()
}

// NewGeneratedActionWithInput invokes the resolved action with a fresh value
// produced by valueFactory, replacing the incoming pipeline value.
func NewGeneratedActionWithInput(
	name string,
	position GeneratedPosition,
	valueFactory func() any,
) action.AnyAction {
	return newGeneratedAction(name, position, func(context.Context, any, action.AnyAction) (any, error) {
		if valueFactory == nil {
			return nil, fmt.Errorf("generated action %q has no direct-input factory", name)
		}
		return valueFactory(), nil
	})
}

// NewGeneratedActionWithArguments overlays a fresh literal argument map onto
// the current input using Flow's normal request semantics. Input-isolated
// actions receive only the explicit arguments.
func NewGeneratedActionWithArguments(
	name string,
	position GeneratedPosition,
	argumentsFactory func() map[string]any,
) action.AnyAction {
	return newGeneratedAction(name, position, func(_ context.Context, input any, resolved action.AnyAction) (any, error) {
		if argumentsFactory == nil {
			return nil, fmt.Errorf("generated action %q has no argument factory", name)
		}
		arguments := argumentsFactory()
		request := compiler.MergeActionArguments(input, arguments, compiler.ActionInputIsolated(resolved))
		return request, nil
	})
}

// NewGeneratedActionWithDynamicArguments evaluates an action's argument map at
// runtime and overlays it onto the current input using Flow's normal request
// semantics. Input-isolated actions receive only the explicit arguments.
func NewGeneratedActionWithDynamicArguments(
	name string,
	position GeneratedPosition,
	argumentsFactory func(context.Context, any, action.AnyAction) (map[string]any, error),
) action.AnyAction {
	return newGeneratedAction(name, position, func(ctx context.Context, input any, resolved action.AnyAction) (any, error) {
		if argumentsFactory == nil {
			return nil, fmt.Errorf("generated action %q has no argument factory", name)
		}
		arguments, err := argumentsFactory(ctx, input, resolved)
		if err != nil {
			return nil, err
		}
		return compiler.MergeActionArguments(input, arguments, compiler.ActionInputIsolated(resolved)), nil
	})
}

// NewGeneratedExplicitPayloadAction evaluates a pipeline call's argument map at
// runtime and invokes target with that map as the complete request.
func NewGeneratedExplicitPayloadAction(
	target action.AnyAction,
	position GeneratedPosition,
	argumentsFactory func(context.Context, any, action.AnyAction) (map[string]any, error),
) action.AnyAction {
	if target == nil {
		return action.New("generated.arguments", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated explicit payload has no target"))
		}).Build()
	}
	name := "generated.arguments"
	if descriptor := target.Describe(); descriptor != nil && descriptor.Name != "" {
		name = descriptor.Name
	}
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		if argumentsFactory == nil {
			return nil, newGeneratedActionError(position, errors.New("generated explicit payload has no argument factory"))
		}
		arguments, err := argumentsFactory(ctx, input, target)
		if err != nil {
			return nil, newGeneratedActionError(position, err)
		}
		return action.InvokeAny(ctx, target, arguments)
	}).Build()
}

// NewGeneratedBoundActionWithDynamicArguments evaluates named arguments at
// runtime and overlays them onto the current input before invoking a bound
// action. Input-isolated actions receive only the explicit arguments.
func NewGeneratedBoundActionWithDynamicArguments(
	name string,
	position GeneratedPosition,
	target action.AnyAction,
	argumentsFactory func(context.Context, any, action.AnyAction) (map[string]any, error),
) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		if target == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated bound action %q has no target", name))
		}
		if argumentsFactory == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated bound action %q has no argument factory", name))
		}
		arguments, err := argumentsFactory(ctx, input, target)
		if err != nil {
			return nil, newGeneratedActionError(position, err)
		}
		request := compiler.MergeActionArguments(input, arguments, compiler.ActionInputIsolated(target))
		invoke := func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, target, input)
		}
		return invokeGeneratedAction(ctx, position, name, request, invoke)
	}).Build()
}

// NewGeneratedLiteral creates a Kernel step that returns a fresh literal value
// on each execution. Fresh containers prevent one run's action mutations from
// affecting the next run.
func NewGeneratedLiteral(position GeneratedPosition, valueFactory func() any) action.AnyAction {
	return action.New("literal", func(ctx context.Context, input any) (any, error) {
		if valueFactory == nil {
			return nil, newGeneratedActionError(position, errors.New("generated literal has no value factory"))
		}
		invoke := func(context.Context, any) (any, error) { return valueFactory(), nil }
		return invokeGeneratedAction(ctx, position, "literal", input, invoke)
	}).Build()
}

// NewGeneratedValue evaluates a dynamic pipeline value with access to the
// current execution context and input, matching Flow's value expression step.
func NewGeneratedValue(position GeneratedPosition, resolve func(context.Context, any) (any, error)) action.AnyAction {
	return action.New("value", func(runCtx context.Context, input any) (any, error) {
		if resolve == nil {
			return nil, newGeneratedActionError(position, errors.New("generated value has no evaluator"))
		}
		value, err := resolve(runCtx, input)
		if err != nil {
			return nil, newGeneratedActionError(position, secret.SanitizeError(err, input))
		}
		return value, nil
	}).Build()
}

// NewGeneratedBoundAction wraps an immutable action that is constructed as
// part of the generated program rather than resolved from a runtime bundle.
func NewGeneratedBoundAction(name string, position GeneratedPosition, bound action.AnyAction) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		if bound == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated action %q has no bound implementation", name))
		}
		boundForRun := bound
		if resolver, ok := contracts.ActionResolverFromContext(ctx).(*executionResolver); ok {
			boundForRun = bound.CloneWithHooks(resolver.hooks...)
		}
		invoke := func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, boundForRun, input)
		}
		return invokeGeneratedAction(ctx, position, name, input, invoke)
	}).Build()
}

func newGeneratedAction(
	name string,
	position GeneratedPosition,
	requestFactory func(context.Context, any, action.AnyAction) (any, error),
) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		resolver := contracts.ActionResolverFromContext(ctx)
		if resolver == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated action %q has no execution resolver", name))
		}
		resolved, ok := resolver.Action(name)
		if !ok {
			return nil, newGeneratedActionError(position, fmt.Errorf("action %q is not registered in this generated executable", name))
		}

		resolved = compiler.WithStrictValidation(ctx, resolved)

		request := input
		if requestFactory != nil {
			var err error
			request, err = requestFactory(ctx, input, resolved)
			if err != nil {
				return nil, newGeneratedActionError(position, err)
			}
		}
		invoke := func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, resolved, input)
		}
		return invokeGeneratedAction(ctx, position, name, request, invoke)
	}).Build()
}

func invokeGeneratedAction(
	ctx context.Context,
	position GeneratedPosition,
	name string,
	input any,
	invoke func(context.Context, any) (any, error),
) (any, error) {
	if journal, ok := generatedJournalKey.From(ctx); ok && journal != nil {
		stepName := fmt.Sprintf("%s|%s", position.String(), name)
		invoke = runnerStepMiddleware(journal, stepName)(invoke)
	}
	output, err := invoke(ctx, input)
	if err != nil && position.Line > 0 {
		return nil, newGeneratedActionError(position, err)
	}
	return output, err
}

// NewGeneratedIf builds Flow if semantics from a static bool condition. The
// condition is restricted during code generation; only the selected child runs.
func NewGeneratedIf(condition bool, position GeneratedPosition, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	if thenBranch == nil {
		return action.New("if.evaluate", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated if expression has no then branch"))
		}).Tag("control", "if").Build()
	}
	thenBranch = compiler.WithChildExpressionScopeAction(thenBranch)
	if elseBranch != nil {
		elseBranch = compiler.WithChildExpressionScopeAction(elseBranch)
	}
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !compiler.HasExpressionScope(execCtx) {
			execCtx = compiler.WithExpressionScope(execCtx, input)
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

// NewGeneratedDynamicIf builds Flow if semantics from a direct Go condition
// evaluator. The evaluator receives the current expression environment; it is
// invoked once, and its result must be a concrete bool.
func NewGeneratedDynamicIf(condition func(map[string]any) (any, error), position GeneratedPosition, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	return newGeneratedDynamicIf(condition, nil, position, thenBranch, elseBranch)
}

// NewGeneratedDynamicIfReferencing builds a generated dynamic if that only
// materializes the top-level input names referenced by its condition.
func NewGeneratedDynamicIfReferencing(condition func(map[string]any) (any, error), referencedNames []string, position GeneratedPosition, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	return newGeneratedDynamicIf(condition, referencedNames, position, thenBranch, elseBranch)
}

func newGeneratedDynamicIf(condition func(map[string]any) (any, error), referencedNames []string, position GeneratedPosition, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	if condition == nil || thenBranch == nil {
		return action.New("if.evaluate", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated dynamic if requires a condition and then branch"))
		}).Tag("control", "if").Build()
	}
	thenBranch = compiler.WithChildExpressionScopeAction(thenBranch)
	if elseBranch != nil {
		elseBranch = compiler.WithChildExpressionScopeAction(elseBranch)
	}
	return action.New("if.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !compiler.HasExpressionScope(execCtx) {
			execCtx = compiler.WithExpressionScope(execCtx, input)
		}
		var environment map[string]any
		if referencedNames == nil {
			environment = compiler.BuildExpressionEnv(input)
		} else {
			environment = generatedIfReferencedEnvironment(input, referencedNames)
		}
		environment = MergeGeneratedCLIEnvironment(execCtx, environment)
		environment = compiler.MergeSymbolNamespaces(execCtx, environment)
		value, err := condition(environment)
		if err != nil {
			return nil, newGeneratedActionError(position, xerr.Validation("if: condition evaluation failed", err))
		}
		conditionValue, ok := value.(bool)
		if !ok {
			return nil, newGeneratedActionError(position, xerr.Validation(fmt.Sprintf("if: condition must return bool, got %T", value)))
		}
		if conditionValue {
			return action.InvokeAny(execCtx, thenBranch, input)
		}
		if elseBranch == nil {
			return input, nil
		}
		return action.InvokeAny(execCtx, elseBranch, input)
	}).Tag("control", "if").Build()
}

func generatedIfReferencedEnvironment(input any, referencedNames []string) map[string]any {
	requested := make(map[string]struct{}, len(referencedNames))
	for _, name := range referencedNames {
		requested[name] = struct{}{}
	}
	if values, ok := input.(map[string]any); ok {
		return generatedIfMapReferencedEnvironment(values, requested)
	}
	environment := compiler.BuildEnv(input)
	value := reflect.ValueOf(input)
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return environment
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return environment
	}
	generatedIfAddReferencedStructFields(environment, value, requested)
	return environment
}

// NewGeneratedInlineAssert builds the `assert(condition, message)` guard.
// Condition and messageExpression are evaluated against the current request and
// expression scope without compiling Flow or expr source at runtime.
func NewGeneratedInlineAssert(
	conditionSource string,
	condition func(map[string]any) (any, error),
	staticMessage string,
	messageExpressionSource string,
	messageExpression func(map[string]any) (any, error),
) action.AnyAction {
	return action.New("assert", func(runCtx context.Context, input any) (any, error) {
		if !compiler.HasExpressionScope(runCtx) {
			runCtx = compiler.WithExpressionScope(runCtx, input)
		}
		environment := compiler.MergeSymbolNamespaces(runCtx, compiler.BuildEnv(input))
		environment = MergeGeneratedCLIEnvironment(runCtx, environment)
		var (
			value   any
			evalErr error
		)
		if condition == nil {
			evalErr = errors.New("generated assert has no condition evaluator")
		} else {
			value, evalErr = condition(environment)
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
		if messageExpression != nil {
			messageValue, messageErr := messageExpression(environment)
			if messageErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q could not be evaluated: %v", failure, messageExpressionSource, messageErr), messageErr)
			}
			message, isString := messageValue.(string)
			if !isString {
				return nil, xerr.Validation(fmt.Sprintf("assert: %s; message expression %q returned %T, want string", failure, messageExpressionSource, messageValue))
			}
			if message != "" {
				return nil, xerr.Validation(message)
			}
		}
		return nil, xerr.Validation("assert: " + failure)
	}).Tag("guard", "assert").Build()
}

func generatedIfMapReferencedEnvironment(values map[string]any, requested map[string]struct{}) map[string]any {
	environment := make(map[string]any, len(requested)+1)
	for name := range requested {
		if value, exists := values[name]; exists {
			environment[name] = value
		}
	}
	environment[compiler.ExpressionRootName] = values
	return environment
}

func generatedIfFieldMatches(field *compiler.ExpressionField, requested map[string]struct{}) bool {
	for _, alias := range field.PrimaryAliases() {
		if generatedIfIgnoredAlias(alias) {
			continue
		}
		if _, wanted := requested[alias]; wanted {
			return true
		}
	}
	for _, alias := range field.SnakeAliases() {
		if generatedIfIgnoredAlias(alias) {
			continue
		}
		if _, wanted := requested[alias]; wanted {
			return true
		}
	}
	return false
}

func generatedIfReservedAlias(alias string) bool {
	return alias == compiler.ExpressionInputName || alias == compiler.ExpressionRootName || alias == compiler.ExpressionStateName
}

func generatedIfIgnoredAlias(alias string) bool {
	if generatedIfReservedAlias(alias) {
		return true
	}
	_, builtin := compiler.ExpressionBuiltinCollision(alias)
	return builtin
}

func generatedIfAddReferencedStructFields(environment map[string]any, value reflect.Value, requested map[string]struct{}) {
	type selectedField struct {
		field *compiler.ExpressionField
		value reflect.Value
	}
	var selected []*selectedField
	fields := compiler.ExpressionStructFields(value.Type())
	for index := range fields {
		field := &fields[index]
		if !generatedIfFieldMatches(field, requested) {
			continue
		}
		fieldValue, ok := compiler.ExpressionFieldValue(value, field.Index)
		if !ok || !fieldValue.CanInterface() {
			continue
		}
		selected = append(selected, &selectedField{field: field, value: fieldValue})
	}
	for index := range selected {
		current := selected[index]
		for _, alias := range current.field.PrimaryAliases() {
			if generatedIfIgnoredAlias(alias) {
				continue
			}
			if _, wanted := requested[alias]; !wanted {
				continue
			}
			if _, exists := environment[alias]; !exists {
				environment[alias] = current.value.Interface()
			}
		}
	}
	for index := range selected {
		current := selected[index]
		for _, alias := range current.field.SnakeAliases() {
			if generatedIfIgnoredAlias(alias) {
				continue
			}
			if _, wanted := requested[alias]; !wanted {
				continue
			}
			if _, exists := environment[alias]; !exists {
				environment[alias] = current.value.Interface()
			}
		}
	}
}

// GeneratedIfConditionPath reads one statically generated identifier/member
// path from the current Flow expression environment without interpreting source.
func GeneratedIfConditionPath(environment map[string]any, path ...string) (any, error) {
	if len(path) == 0 {
		return nil, errors.New("generated if condition path is empty")
	}
	value, ok := environment[path[0]]
	if !ok {
		// Flow represents missing bindings as nil; strict bool validation reports it at the condition.
		//nolint:nilnil // preserve Flow's missing-value semantics for generated conditions
		return nil, nil
	}
	for _, member := range path[1:] {
		var err error
		value, err = generatedIfConditionMember(value, member)
		if err != nil {
			return nil, err
		}
	}
	return value, nil
}

func generatedIfConditionMember(value any, member string) (any, error) {
	if value == nil {
		return nil, fmt.Errorf("generated if condition cannot read member %q from nil", member)
	}
	reflected := reflect.ValueOf(value)
	for reflected.Kind() == reflect.Interface || reflected.Kind() == reflect.Pointer {
		if reflected.IsNil() {
			return nil, fmt.Errorf("generated if condition cannot read member %q from nil %T", member, value)
		}
		reflected = reflected.Elem()
	}
	switch reflected.Kind() {
	case reflect.Map:
		keyType := reflected.Type().Key()
		if keyType.Kind() != reflect.String {
			return nil, fmt.Errorf("generated if condition cannot read string member %q from map with %s keys", member, keyType)
		}
		field := reflected.MapIndex(reflect.ValueOf(member).Convert(keyType))
		if !field.IsValid() {
			// Flow represents absent payload members as nil; strict bool validation reports it at the condition.
			//nolint:nilnil // preserve Flow's missing-value semantics for generated conditions
			return nil, nil
		}
		return field.Interface(), nil
	case reflect.Struct:
		field := reflected.FieldByName(member)
		if !field.IsValid() {
			// Accept the same snake_case and tag aliases as projections.
			field = generatedProjectionStructField(reflected, member)
		}
		if !field.IsValid() || !field.CanInterface() {
			return nil, fmt.Errorf("generated if condition member %q is unavailable on %T", member, value)
		}
		return field.Interface(), nil
	case reflect.Invalid, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.Chan,
		reflect.Func, reflect.Interface, reflect.Pointer, reflect.Slice, reflect.String, reflect.UnsafePointer:
		return nil, fmt.Errorf("generated if condition cannot read member %q from %T", member, value)
	}
	return nil, fmt.Errorf("generated if condition cannot read member %q from %T", member, value)
}

// GeneratedIfConditionBool applies Flow's strict bool requirement to a
// generated logical operand; it does not coerce truthy values.
func GeneratedIfConditionBool(value any, operator string) (bool, error) {
	condition, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("if condition operator %q requires bool, got %T", operator, value)
	}
	return condition, nil
}

// GeneratedIfConditionEqual compares already evaluated values with expr's
// equality rules, so that for example int64(5) equals float64(5) as it does
// in source execution.
func GeneratedIfConditionEqual(left, right any) bool {
	return exprruntime.Equal(left, right)
}

// GeneratedIfConditionString applies expr's string() builtin to an already
// evaluated value, including interpolated condition fragments.
func GeneratedIfConditionString(value any) string {
	return fmt.Sprintf("%v", value)
}

// NewGeneratedConditional creates a static Kernel conditional with Flow's
// child expression scopes, bool normalization, and lazy branch selection.
func NewGeneratedConditional(condition, thenBranch, elseBranch action.AnyAction) action.AnyAction {
	if condition == nil || thenBranch == nil {
		return action.New("conditional", func(context.Context, any) (any, error) {
			return nil, errors.New("generated conditional requires a condition and then branch")
		}).Build()
	}
	condition = compiler.WithChildExpressionScopeAction(condition)
	condition = action.Dynamic(condition).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, input any) (any, error) {
			value, err := next(ctx, input)
			if err != nil {
				return nil, err
			}
			reflected := reflect.ValueOf(value)
			if reflected.IsValid() && reflected.Kind() == reflect.Bool {
				return reflected.Bool(), nil
			}
			return value, nil
		}
	}).Build()
	thenBranch = compiler.WithChildExpressionScopeAction(thenBranch)
	if elseBranch != nil {
		elseBranch = compiler.WithChildExpressionScopeAction(elseBranch)
	}
	return action.TernaryAny("conditional", condition, thenBranch, elseBranch).Build()
}

// NewGeneratedBinding installs a named expression value while preserving the
// inner action's identity in the generated Kernel graph.
func NewGeneratedBinding(name string, position GeneratedPosition, inner action.AnyAction) action.AnyAction {
	if inner == nil {
		return action.New("binding", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated binding %q has no inner action", name))
		}).Build()
	}
	return action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if !compiler.HasExpressionScope(ctx) {
				ctx = compiler.WithExpressionScope(ctx, request)
			}
			output, err := next(ctx, request)
			if err != nil {
				compiler.MarkExpressionBindingUnavailable(ctx, name)
				return nil, err
			}
			if err := compiler.BindExpressionValue(ctx, name, output); err != nil {
				return nil, newGeneratedActionError(position, xerr.Validation(err.Error()))
			}
			return output, nil
		}
	}).Build()
}

// NewGeneratedFallback builds the `||` fallback operator from two generated
// actions. Each arm gets an isolated child expression scope, matching source
// compilation.
func NewGeneratedFallback(position GeneratedPosition, primary, fallback action.AnyAction) action.AnyAction {
	if primary == nil || fallback == nil {
		return action.New("fallback", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("generated fallback requires primary and fallback actions"))
		}).Build()
	}
	primary = compiler.WithChildExpressionScopeAction(primary)
	fallback = compiler.WithChildExpressionScopeAction(fallback)
	return action.FirstSuccessAny("fallback", primary, fallback).Build()
}

// GeneratedErrorGuardCase is one statically lowered `? on_error` branch.
type GeneratedErrorGuardCase struct {
	Kind   xerr.Kind
	Else   bool
	Action action.AnyAction
}

// NewGeneratedErrorGuard builds the `? on_error { ... }` expression guard from
// generated protected and recovery actions.
func NewGeneratedErrorGuard(position GeneratedPosition, protected action.AnyAction, cases []GeneratedErrorGuardCase) action.AnyAction {
	if protected == nil {
		return action.New("on_error.guard", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, errors.New("on_error: missing protected expression"))
		}).Tag("error", "recovery").Build()
	}
	loweredCases := append([]GeneratedErrorGuardCase(nil), cases...)
	return action.CatchAny("on_error.guard", protected, func(ctx context.Context, request any, primaryErr error) (any, error) {
		if terminalErr := onerruntime.TerminalRecoveryError(ctx, primaryErr); terminalErr != nil {
			return nil, terminalErr
		}
		kind := xerr.From(primaryErr).Kind
		var selected *GeneratedErrorGuardCase
		for index := range loweredCases {
			if loweredCases[index].Else || loweredCases[index].Kind == kind {
				selected = &loweredCases[index]
				break
			}
		}
		if selected == nil {
			return nil, primaryErr
		}
		if selected.Action == nil {
			return nil, newGeneratedActionError(position, errors.New("on_error: recovery expression has no generated action"))
		}
		handlerInput := onerruntime.RecoveryActionEnvironment(request, primaryErr)
		result, handlerErr := action.InvokeAny(ctx, selected.Action, handlerInput)
		if handlerErr != nil {
			return nil, fmt.Errorf("on_error recovery handler failed: %w", errors.Join(primaryErr, handlerErr))
		}
		return result, nil
	}).Tag("error", "recovery").Build()
}

// GeneratedParallelBranch describes one statically generated Flow parallel
// branch. Name is the source action name used as its result-map key; direct
// value branches retain Flow's legacy "const" key.
type GeneratedParallelBranch struct {
	Name        string
	DirectValue bool
	Action      action.AnyAction
}

// GeneratedNamedParallelBranch describes one branch with an explicit Flow
// result label.
type GeneratedNamedParallelBranch struct {
	Label  string
	Action action.AnyAction
}

type generatedNamedParallelTask struct {
	index int
	input any
}

type generatedNamedParallelActionBranch struct {
	label  string
	action action.AnyAction
}

// NewGeneratedNamedParallel builds the labeled parallel block used by Flow's
// `parallel { label: expression, ... }` syntax.
func NewGeneratedNamedParallel(generated []GeneratedNamedParallelBranch) action.AnyAction {
	invalid := func(err error) action.AnyAction {
		return action.New("parallel", func(context.Context, any) (any, error) { return nil, err }).Build()
	}
	if len(generated) == 0 {
		return invalid(errors.New("generated named parallel requires at least one branch"))
	}
	branches := make([]generatedNamedParallelActionBranch, len(generated))
	labels := make(map[string]struct{}, len(generated))
	for index, branch := range generated {
		if strings.TrimSpace(branch.Label) == "" {
			return invalid(fmt.Errorf("generated named parallel branch %d has no label", index+1))
		}
		if _, exists := labels[branch.Label]; exists {
			return invalid(fmt.Errorf("generated named parallel has duplicate label %q", branch.Label))
		}
		if branch.Action == nil {
			return invalid(fmt.Errorf("generated named parallel branch %q has no action", branch.Label))
		}
		labels[branch.Label] = struct{}{}
		branches[index] = generatedNamedParallelActionBranch{
			label:  branch.Label,
			action: compiler.WithParallelInputIsolationAction(compiler.WithChildExpressionScopeAction(branch.Action)),
		}
	}
	branchWorker := action.New("parallel.named.branch", func(execCtx context.Context, task generatedNamedParallelTask) (any, error) {
		branch := branches[task.index]
		var result any
		var branchErr error
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					branchErr = fmt.Errorf("panic in parallel branch [%s]: %v", branch.label, recovered)
				}
			}()
			result, branchErr = action.InvokeAny(execCtx, branch.action, task.input)
		}()
		return result, branchErr
	}).Build()
	program := action.New("parallel", func(execCtx context.Context, input any) (map[string]any, error) {
		tasks := make([]generatedNamedParallelTask, len(branches))
		for index := range branches {
			tasks[index] = generatedNamedParallelTask{index: index, input: input}
		}
		outcomes := action.FanOutWithOptions(execCtx, branchWorker, tasks, action.AsyncOptions{})
		results := make(map[string]any, len(branches))
		for index, outcome := range outcomes {
			if outcome.Err != nil {
				return results, fmt.Errorf("parallel branch [%s] failed: %w", branches[index].label, outcome.Err)
			}
			results[branches[index].label] = outcome.Value
		}
		return results, nil
	}).Description(fmt.Sprintf("Heterogeneous parallel execution of %d branches", len(branches)))
	tags := []string{"parallel", "named", "composer"}
	seenTags := map[string]struct{}{"parallel": {}, "named": {}, "composer": {}}
	for _, branch := range branches {
		if meta := branch.action.Describe(); meta != nil {
			for _, tag := range meta.Tags {
				if _, exists := seenTags[tag]; exists {
					continue
				}
				seenTags[tag] = struct{}{}
				tags = append(tags, tag)
			}
		}
	}
	return program.Tag(tags...).Build()
}

// NewGeneratedParallel creates a static Kernel parallel action with Flow's
// branch-local expression scopes, input isolation, and deterministic keys.
func NewGeneratedParallel(generated []GeneratedParallelBranch) action.AnyAction {
	branches := make([]action.AnyAction, len(generated))
	baseKeys := make([]string, len(generated))
	counts := make(map[string]int, len(generated))
	for index, branch := range generated {
		if branch.Action == nil {
			return action.New("parallel", func(context.Context, any) (any, error) {
				return nil, fmt.Errorf("generated parallel branch %d has no action", index+1)
			}).Build()
		}
		branches[index] = compiler.WithParallelInputIsolationAction(
			compiler.WithChildExpressionScopeAction(branch.Action),
		)
		key := branch.Name
		if branch.DirectValue {
			key = "const"
		} else if key == "" {
			key = fmt.Sprintf("branch_%d", index)
			if meta := branch.Action.Describe(); meta != nil && meta.Name != "" {
				key = meta.Name
			}
		}
		baseKeys[index] = key
		counts[key]++
	}

	used := make(map[string]struct{}, len(branches))
	for _, key := range baseKeys {
		if counts[key] == 1 {
			used[key] = struct{}{}
		}
	}
	occurrences := make(map[string]int, len(counts))
	for index, key := range baseKeys {
		label := key
		if counts[key] != 1 {
			occurrences[key]++
			label = fmt.Sprintf("%s#%d", key, occurrences[key])
			for {
				if _, exists := used[label]; !exists {
					break
				}
				label += "#"
			}
			used[label] = struct{}{}
		}
		branches[index] = &generatedParallelLabeledAction{AnyAction: branches[index], name: label}
	}
	return action.ParallelAny("parallel", branches...).Build()
}

type generatedParallelLabeledAction struct {
	action.AnyAction
	name string
}

func (a *generatedParallelLabeledAction) Describe() *action.Meta {
	meta := &action.Meta{Name: a.name}
	if original := a.AnyAction.Describe(); original != nil {
		*meta = *original
		meta.Name = a.name
	}
	return meta
}

func (a *generatedParallelLabeledAction) Children() []action.AnyAction {
	if composite, ok := a.AnyAction.(action.Composite); ok {
		return composite.Children()
	}
	return nil
}

func (a *generatedParallelLabeledAction) CloneWithHooks(hooks ...action.AnyHook) action.AnyAction {
	return &generatedParallelLabeledAction{
		AnyAction: a.AnyAction.CloneWithHooks(hooks...),
		name:      a.name,
	}
}

// GeneratedProgram is the source-free runtime descriptor for a generated Flow
// executable. Its Kernel action graph is immutable and reused across executions.
// SourceHash binds durable state and approval resumes to exactly that build.
type GeneratedProgram struct {
	sourceName string
	sourceHash string
	meta       map[string]any
	program    action.AnyAction
}

// NewGeneratedProgram validates a source-free descriptor and applies configured
// pipeline wrappers once to the already-generated Kernel action graph. Metadata
// must contain runtime metadata only; Flow AST and source text are not retained.
func NewGeneratedProgram(
	sourceName, sourceHash string,
	meta map[string]any,
	program action.AnyAction,
	pipelineWrappers ...compiler.PipelineWrapFunc,
) (GeneratedProgram, error) {
	if strings.TrimSpace(sourceName) == "" {
		return GeneratedProgram{}, errors.New("runner: generated program source name is required")
	}
	decoded, err := hex.DecodeString(sourceHash)
	if err != nil || len(decoded) != sha256.Size {
		return GeneratedProgram{}, errors.New("runner: generated program identity must be a 64-character SHA-256 hex digest")
	}
	if program == nil {
		return GeneratedProgram{}, errors.New("runner: generated Kernel action program is required")
	}
	metaSnapshot := maps.Clone(meta)
	wrapped := program
	for _, wrap := range pipelineWrappers {
		if wrap == nil {
			continue
		}
		next, err := wrap(metaSnapshot, wrapped)
		if err != nil {
			return GeneratedProgram{}, fmt.Errorf("runner: wrap generated Kernel program: %w", err)
		}
		if next != nil {
			wrapped = next
		}
	}
	return GeneratedProgram{
		sourceName: sourceName,
		sourceHash: strings.ToLower(sourceHash),
		meta:       metaSnapshot,
		program:    wrapped,
	}, nil
}

// SourceName returns the logical source name retained for diagnostics and
// durable identity. It does not expose source text.
func (p GeneratedProgram) SourceName() string { return p.sourceName }

// SourceHash returns the generated artifact's stable SHA-256 identity.
func (p GeneratedProgram) SourceHash() string { return p.sourceHash }

// Metadata returns a top-level snapshot of generated runtime metadata.
func (p GeneratedProgram) Metadata() map[string]any { return maps.Clone(p.meta) }

// ExecuteGeneratedProgram runs the prebuilt Kernel action graph through the
// normal runner lifecycle. Per-run hooks, capability clones, secret capture,
// observers, durability, providers, approvals, diagnostics, and shutdown remain
// scoped to this execution; the Kernel graph is never rebuilt here.
func ExecuteGeneratedProgram(ctx context.Context, cfg GeneratedConfig, program GeneratedProgram, payload map[string]any) (Execution, error) {
	if program.program == nil {
		return Execution{}, newGeneratedDiagnosticError(nil, errors.New("runner: generated program is not initialized"), "setup")
	}
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()
	ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	ctx, executionID, identityErr := ensureGeneratedExecutionIdentity(ctx, cfg)
	if identityErr != nil {
		return Execution{}, newGeneratedDiagnosticError(cfg.secretScrubber, identityErr, "setup")
	}
	ctx = generatedJournalKey.With(ctx, cfg.Journal)
	ctx = generatedSchemaRootInputKey.With(ctx, payload)
	if defaults, ok := program.meta["generated.config_cli_defaults"].(map[string]string); ok && len(defaults) != 0 {
		values, hasValues := generatedCLIValuesKey.From(ctx)
		if !hasValues {
			values = GeneratedCLIValues{}
		}
		if len(values.ConfigDefaults) == 0 {
			values.ConfigDefaults = defaults
		}
		ctx = generatedCLIValuesKey.With(ctx, values)
	}

	var runStartStats runtime.MemStats
	if cfg.MeasureAllocs {
		readMemStats(&runStartStats)
	}
	hooks := append([]action.AnyHook(nil), cfg.Hooks...)
	if cfg.EventSink != nil {
		hooks = append(hooks, observe.Hook(cfg.EventSink))
	}
	resolver, err := newExecutionResolverWithScrubber(cfg.Resolver, hooks, cfg.secretScrubber)
	if err != nil {
		result := Execution{ExecutionID: executionID, Meta: maps.Clone(program.meta), Resolver: cfg.Resolver}
		return result, newGeneratedDiagnosticError(cfg.secretScrubber, err, "generated program")
	}

	runtimeProgram := executionProgram{
		action:     program.program,
		meta:       maps.Clone(program.meta),
		resolver:   resolver,
		sourceName: program.sourceName,
		sourceHash: program.sourceHash,
	}
	result, runErr := executeProgramWithSourceHash(
		ctx, cfg, runtimeProgram, "", program.sourceHash, program.sourceName, payload,
		executionID, 0, nil, nil, &runStartStats, withGeneratedExecutionContext, generatedExecutionErrorHandler(cfg.secretScrubber),
	)
	if runErr != nil {
		return result, newGeneratedDiagnosticError(cfg.secretScrubber, runErr, "run")
	}
	return result, nil
}
