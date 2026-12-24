package projection

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
)

// Request is one projection evaluation.
type Request struct {
	Raw   string
	Input any
}

// Evaluator converts a projection body into a value. NewExprEvaluator
// is the production implementation; DefaultEvaluator is a pass-through
// used only in isolated tests.
type Evaluator func(context.Context, Request) (any, error)

// DefaultEvaluator returns the input unchanged.
func DefaultEvaluator(_ context.Context, req Request) (any, error) {
	return req.Input, nil
}

// NewExprEvaluator compiles projection bodies and caches a bounded set of
// programs. The transformation rules are documented in buildProgramSource
// and preprocessDots.
func NewExprEvaluator() Evaluator {
	return newExprEvaluatorWithCache(newProgramCache())
}

func newExprEvaluatorWithCache(cache *programCache) Evaluator {
	viewCache := newExpressionViewTypeCache()
	return func(ctx context.Context, req Request) (any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		body := strings.TrimSpace(req.Raw)
		if body == "" {
			return map[string]any{}, nil
		}

		pipelineInputNames := compiler.ExpressionPipelineInputBindingNames(ctx)
		bindingNames := projectionLexicalBindingNameSet(ctx)
		environment := compiler.MergeSymbolNamespaces(ctx, buildEnv(req.Input))
		var conflictRootBindings projectionRuntimeRootBindings
		hasMapRoot := false
		var rootSelection *expressionRootViewSelection
		var selectionVisibleNames map[string]struct{}
		var selectionProgramKey string
		if root, ok := environment[expressionRootName].(expressionEnvironmentRoot); ok {
			if rootMap, ok := root.value.(map[string]any); ok {
				rootBindings, protectedRootBindings := expressionRootMapBindingSets(rootMap, bindingNames)
				conflictRootBindings = projectionRuntimeRootBindings{visible: rootBindings, protected: protectedRootBindings}
				hasMapRoot = true
				selectionVisibleNames = projectionRuntimeVisibleNames(ctx)
				for name := range environment {
					selectionVisibleNames[name] = struct{}{}
				}
				for name := range rootBindings {
					selectionVisibleNames[name] = struct{}{}
				}
				selectionProgramKey = projectionProgramCacheKey(body, selectionVisibleNames, pipelineInputNames)
				rootSelection, _ = cache.rootViewSelectionWithBindings(body, selectionVisibleNames, pipelineInputNames, bindingNames, rootBindings, rootMap, selectionProgramKey)
			}
		}

		var env map[string]any
		if rootSelection != nil {
			env = normalizeExpressionEnvironmentForProjectionWithRootSelection(ctx, environment, viewCache, body, rootSelection, bindingNames)
		} else {
			env = normalizeExpressionEnvironmentForProjection(ctx, environment, viewCache, body, bindingNames)
		}
		visibleNames := projectionRuntimeVisibleNames(ctx)
		for name := range env {
			visibleNames[name] = struct{}{}
		}
		if rootSelection != nil {
			if projectionVisibleNamesSubset(visibleNames, selectionVisibleNames) {
				visibleNames = selectionVisibleNames
			} else {
				env = normalizeExpressionEnvironmentForProjection(ctx, environment, viewCache, body, bindingNames)
				visibleNames = projectionRuntimeVisibleNames(ctx)
				for name := range env {
					visibleNames[name] = struct{}{}
				}
			}
		}
		if err := rejectUnavailableProjectionBindings(body, compiler.ExpressionUnavailableBindingNames(ctx), env); err != nil {
			return nil, xerr.Validation(err.Error())
		}
		var program *vm.Program
		var err error
		if selectionProgramKey != "" && sameProjectionVisibleNames(selectionVisibleNames, visibleNames) {
			program, err = cache.compileScopedWithKeyAndBindings(body, visibleNames, pipelineInputNames, bindingNames, selectionProgramKey)
		} else {
			program, err = cache.compileScopedWithBindings(body, visibleNames, pipelineInputNames, bindingNames)
		}
		if err != nil {
			return nil, err
		}
		conflictInput := env[expressionRootName]
		if hasMapRoot {
			conflictInput = conflictRootBindings
		}
		if conflictErr := rejectRuntimeProjectionBindingConflict(ctx, body, conflictInput); conflictErr != nil {
			return nil, conflictErr
		}

		output, err := compiler.RunExpression(ctx, program, env)
		if err != nil {
			if isProjectionMemoryBudgetError(err) {
				return nil, newProjectionMemoryBudgetError(err)
			}
			return nil, xerr.BadRequest(fmt.Sprintf("%s: %v", projectionEvaluationMessage(req.Raw), err))
		}
		return output, nil
	}
}

type programCache struct {
	entries           sync.Map
	entryCount        atomic.Int64
	rootPathPlans     sync.Map
	rootPathPlanCount atomic.Int64
}

// Dynamic projection bodies and input binding sets must not grow these
// process-lifetime caches without bound. New entries compile normally after
// the cap but are not retained.
const maxCachedProjectionEntries = 256

func newProgramCache() *programCache { return &programCache{} }

func loadOrStoreBounded(cache *sync.Map, count *atomic.Int64, key string, value any) any {
	if cached, ok := cache.Load(key); ok {
		return cached
	}
	for {
		current := count.Load()
		if current >= maxCachedProjectionEntries {
			return value
		}
		if count.CompareAndSwap(current, current+1) {
			break
		}
	}
	actual, loaded := cache.LoadOrStore(key, value)
	if loaded {
		count.Add(-1)
	}
	return actual
}

func projectionRuntimeVisibleNames(ctx context.Context) map[string]struct{} {
	names := map[string]struct{}{
		expressionInputName: {},
		expressionRootName:  {},
		expressionStateName: {},
	}
	for _, name := range compiler.ExpressionBindingNames(ctx) {
		names[name] = struct{}{}
	}
	for name := range compiler.LocalSymbolsFrom(ctx) {
		names[name] = struct{}{}
	}
	for _, name := range compiler.NamespaceNames() {
		names[name] = struct{}{}
	}
	return names
}

func (c *programCache) compile(raw string) (*vm.Program, error) {
	return c.compileScoped(raw, nil, nil)
}

func (c *programCache) compileScoped(raw string, visibleNames, pipelineInputNames map[string]struct{}) (*vm.Program, error) {
	return c.compileScopedWithBindings(raw, visibleNames, pipelineInputNames, pipelineInputNames)
}

func (c *programCache) compileScopedWithBindings(raw string, visibleNames, pipelineInputNames, bindingNames map[string]struct{}) (*vm.Program, error) {
	return c.compileWithOptions(raw, visibleNames, pipelineInputNames, bindingNames, nil, expr.AllowUndefinedVariables(), spreadMergeOption)
}

// compileScopedWithKey reuses a key built from the same visible-name sets.
func (c *programCache) compileScopedWithKey(raw string, visibleNames, pipelineInputNames map[string]struct{}, key string) (*vm.Program, error) {
	return c.compileScopedWithKeyAndBindings(raw, visibleNames, pipelineInputNames, pipelineInputNames, key)
}

func (c *programCache) compileScopedWithKeyAndBindings(raw string, visibleNames, pipelineInputNames, bindingNames map[string]struct{}, key string) (*vm.Program, error) {
	return c.compileWithKey(raw, key, visibleNames, pipelineInputNames, bindingNames, nil, expr.AllowUndefinedVariables(), spreadMergeOption)
}

func (c *programCache) compileWithOptions(
	raw string,
	visibleNames map[string]struct{},
	pipelineInputNames map[string]struct{},
	bindingNames map[string]struct{},
	sourceRewrite func(string) string,
	options ...expr.Option,
) (*vm.Program, error) {
	key := projectionProgramCacheKey(raw, visibleNames, pipelineInputNames, bindingNames)
	return c.compileWithKey(raw, key, visibleNames, pipelineInputNames, bindingNames, sourceRewrite, options...)
}

func (c *programCache) compileWithKey(
	raw string,
	key string,
	visibleNames map[string]struct{},
	pipelineInputNames map[string]struct{},
	bindingNames map[string]struct{},
	sourceRewrite func(string) string,
	options ...expr.Option,
) (*vm.Program, error) {
	if cached, ok := c.entries.Load(key); ok {
		if program, ok := cached.(*vm.Program); ok {
			return program, nil
		}
		// Cache corrupted or wrong type; fall through and recompile.
		if c.entries.CompareAndDelete(key, cached) {
			c.entryCount.Add(-1)
		}
	}

	source, err := buildProgramSourceWithScopes(raw, visibleNames, bindingNames, pipelineInputNames)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(raw), err))
	}
	if sourceRewrite != nil {
		source = sourceRewrite(source)
	}
	program, err := compiler.CompileExpression(source, options...)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(raw), err))
	}

	loadOrStoreBounded(&c.entries, &c.entryCount, key, program)
	return program, nil
}

func projectionProgramCacheKey(raw string, visibleNames, pipelineInputNames map[string]struct{}, bindingNames ...map[string]struct{}) string {
	if len(visibleNames) == 0 && len(pipelineInputNames) == 0 {
		if len(bindingNames) == 0 || len(bindingNames[0]) == 0 {
			return raw
		}
	}
	names := make([]string, 0, len(visibleNames))
	for name := range visibleNames {
		names = append(names, name)
	}
	sort.Strings(names)
	pipelineNames := make([]string, 0, len(pipelineInputNames))
	for name := range pipelineInputNames {
		pipelineNames = append(pipelineNames, name)
	}
	sort.Strings(pipelineNames)
	bindings := make([]string, 0)
	if len(bindingNames) > 0 {
		for name := range bindingNames[0] {
			bindings = append(bindings, name)
		}
		sort.Strings(bindings)
	}
	return raw + "\x00visible\x00" + strings.Join(names, "\x00") + "\x00typed-inputs\x00" + strings.Join(pipelineNames, "\x00") + "\x00bindings\x00" + strings.Join(bindings, "\x00")
}

func projectionLexicalBindingNameSet(ctx context.Context) map[string]struct{} {
	names := compiler.ExpressionBindingNames(ctx)
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}

// buildEnv marks the input root for one-pass view normalization.
func buildEnv(input any) map[string]any {
	return map[string]any{expressionRootName: expressionEnvironmentRoot{value: input}}
}
