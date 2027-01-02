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
	"github.com/nexssp/flow/flowruntime"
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
	return flowruntime.NewStaticIf(condition, thenBranch, elseBranch)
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
	environment := func(execCtx context.Context, input any) map[string]any {
		var env map[string]any
		if referencedNames == nil {
			env = compiler.BuildExpressionEnv(input)
		} else {
			env = generatedIfReferencedEnvironment(input, referencedNames)
		}
		env = MergeGeneratedCLIEnvironment(execCtx, env)
		return compiler.MergeSymbolNamespaces(execCtx, env)
	}
	return flowruntime.NewIf(
		func(_ context.Context, env map[string]any) (any, error) { return condition(env) },
		environment, thenBranch, elseBranch,
		func(err error) error { return newGeneratedActionError(position, err) },
	)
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
	environment := func(ctx context.Context, input any) map[string]any {
		env := compiler.MergeSymbolNamespaces(ctx, compiler.BuildEnv(input))
		return MergeGeneratedCLIEnvironment(ctx, env)
	}
	var conditionEval, messageEval func(context.Context, map[string]any) (any, error)
	if condition != nil {
		conditionEval = func(_ context.Context, env map[string]any) (any, error) { return condition(env) }
	}
	if messageExpression != nil {
		messageEval = func(_ context.Context, env map[string]any) (any, error) { return messageExpression(env) }
	}
	return flowruntime.NewAssert(conditionSource, staticMessage, messageExpressionSource, environment, conditionEval, messageEval)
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
	condition = flowruntime.NormalizeConditionalCondition(condition)
	thenBranch = compiler.WithChildExpressionScopeAction(thenBranch)
	if elseBranch != nil {
		elseBranch = compiler.WithChildExpressionScopeAction(elseBranch)
	}
	return action.TernaryAny("conditional", condition, thenBranch, elseBranch).Build()
}

// NewGeneratedBinding installs a named expression value while preserving the
// inner action's identity in the generated Kernel graph.
func NewGeneratedBinding(name string, position GeneratedPosition, inner action.AnyAction) action.AnyAction {
	return NewGeneratedBindingSelection(name, position, nil, inner)
}

// NewGeneratedBindingSelection is NewGeneratedBinding with an optional
// selection plan, mirroring the source path exactly.
func NewGeneratedBindingSelection(name string, position GeneratedPosition, plan *flowruntime.SelectionPlan, inner action.AnyAction) action.AnyAction {
	if inner == nil {
		return action.New("binding", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated binding %q has no inner action", name))
		}).Build()
	}
	return flowruntime.NewBindingSelection(name, plan, inner)
}

// NewGeneratedAsMerge merges the inner result into the payload under
// name, mirroring the source :as= modifier exactly.
func NewGeneratedAsMerge(name string, position GeneratedPosition, inner action.AnyAction) action.AnyAction {
	if inner == nil {
		return action.New("as-merge", func(context.Context, any) (any, error) {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated :as=%s has no inner action", name))
		}).Build()
	}
	return flowruntime.NewAsMerge(name, inner)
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
	return flowruntime.NewFallback(
		flowruntime.WithChildExpressionScopeAction(primary),
		flowruntime.WithChildExpressionScopeAction(fallback),
	)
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
	loweredCases := make([]flowruntime.ErrorGuardCase, len(cases))
	for index, current := range cases {
		loweredCases[index] = flowruntime.ErrorGuardCase{Kind: current.Kind, Else: current.Else, Action: current.Action}
	}
	return flowruntime.NewErrorGuard(protected, loweredCases, onerruntime.TerminalRecoveryError, onerruntime.RecoveryActionEnvironment)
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
type GeneratedNamedParallelBranch = flowruntime.NamedParallelBranch

// NewGeneratedNamedParallel builds the labeled parallel block used by Flow's
// `parallel { label: expression, ... }` syntax.
func NewGeneratedNamedParallel(generated []GeneratedNamedParallelBranch) action.AnyAction {
	branches := make([]flowruntime.NamedParallelBranch, len(generated))
	for index, branch := range generated {
		if branch.Action != nil {
			branch.Action = flowruntime.PrepareParallelBranch(branch.Action)
		}
		branches[index] = branch
	}
	return flowruntime.NewNamedParallel(branches)
}

// NewGeneratedParallel creates a static Kernel parallel action with Flow's
// branch-local expression scopes, input isolation, and deterministic keys.
func NewGeneratedParallel(generated []GeneratedParallelBranch) action.AnyAction {
	branches := make([]action.AnyAction, len(generated))
	info := make([]flowruntime.ParallelBranchInfo, len(generated))
	for index, branch := range generated {
		if branch.Action == nil {
			return action.New("parallel", func(context.Context, any) (any, error) {
				return nil, fmt.Errorf("generated parallel branch %d has no action", index+1)
			}).Build()
		}
		branches[index] = flowruntime.PrepareParallelBranch(branch.Action)
		info[index] = flowruntime.ParallelBranchInfo{Name: branch.Name, DirectValue: branch.DirectValue}
	}
	branches = flowruntime.LabelParallelBranches(branches, info, true)
	return action.ParallelAny("parallel", branches...).Build()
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
	// Inject the configured store and scope the idempotency token to it on
	// a cloned scope: the caller's token is never mutated, nested calls
	// re-scope from the bare token instead of stacking prefixes, and a nil
	// store preserves an outer execution's store and scoping. A typed-nil
	// cfg.IdempotencyStore is not detected here (interface-nil check only),
	// matching the journal key above.
	//
	// A3 trace merge (Step 5): withGeneratedIdempotencyScope deep-copies
	// the scope (including TraceEvents) via xctx.WithIdempotencyKeyCloned,
	// so in-execution events land on the clone; the deferred merge below
	// replays the new suffix onto the caller's scope on every exit path,
	// including setup failures after this point. The merge runs only
	// when a clone actually happened (didClone) — without one both
	// contexts share one scope and replaying would duplicate every
	// in-execution event. Offsets use the kernel append counter rather
	// than trace length so a saturated trace ring still merges its
	// surviving tail instead of dropping everything.
	callerCtx := ctx
	preCallAppended := xctx.TraceAppendCountFrom(ctx)
	var didClone bool
	defer func() {
		if didClone {
			mergeTraceEventsFromClonedScope(callerCtx, ctx, preCallAppended, xctx.TraceAppendCountFrom(ctx))
		}
	}()
	ctx, didClone = withGeneratedIdempotencyScope(ctx, cfg.IdempotencyStore)
	// Bind host policy backends (rate limiter, cache layers, breaker
	// backend/registry) for context-resolved generated modifiers.
	ctx = withGeneratedPolicyServices(ctx, cfg)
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
