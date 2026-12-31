package projection

import (
	"context"
	"fmt"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"github.com/expr-lang/expr/vm"
	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/lru"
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

//nolint:gocyclo // Warm evaluation keeps scope preparation and cache lookup in one pass.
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
		visibleNames := projectionRuntimeVisibleNames(ctx)
		for name := range environment {
			visibleNames[name] = struct{}{}
		}
		for _, name := range compiler.ExpressionUnavailableBindingNames(ctx) {
			// Failed `as` bindings remain lexical names. Keeping them visible lets
			// source rewriting reach the dedicated unavailable-binding diagnostic.
			visibleNames[name] = struct{}{}
		}
		var conflictRootBindings projectionRuntimeRootBindings
		hasMapRoot := false
		var rootMap map[string]any
		var rootBindings map[string]struct{}
		var protectedRootBindings map[string]struct{}
		if root, ok := environment[expressionRootName].(expressionEnvironmentRoot); ok {
			if currentRootMap, ok := root.value.(map[string]any); ok {
				rootMap = currentRootMap
				rootBindings, protectedRootBindings = expressionRootMapBindingSets(currentRootMap, bindingNames)
				conflictRootBindings = projectionRuntimeRootBindings{visible: rootBindings, protected: protectedRootBindings}
				hasMapRoot = true
				selectionVisibleNames := make(map[string]struct{}, len(visibleNames)+len(rootBindings))
				for name := range visibleNames {
					selectionVisibleNames[name] = struct{}{}
				}
				for name := range rootBindings {
					selectionVisibleNames[name] = struct{}{}
				}
				visibleNames = selectionVisibleNames
			} else if visibleRootBindings := expressionRootVisibleBindingNames(root.value, bindingNames); len(visibleRootBindings) > 0 {
				selectionVisibleNames := make(map[string]struct{}, len(visibleNames)+len(visibleRootBindings))
				for name := range visibleNames {
					selectionVisibleNames[name] = struct{}{}
				}
				for name := range visibleRootBindings {
					selectionVisibleNames[name] = struct{}{}
				}
				visibleNames = selectionVisibleNames
			}
		}

		source, err := buildProgramSourceWithScopes(body, visibleNames, bindingNames, pipelineInputNames)
		if err != nil {
			return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(body), err))
		}
		entry, err := cache.compileSource(source)
		if err != nil {
			return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(body), err))
		}
		program := entry.program
		referencedNames := entry.referencedNames
		var rootSelection *expressionRootViewSelection
		if hasMapRoot {
			rootSelection, _ = cache.rootViewSelectionForProgram(source, entry.tree, referencedIdentifiersFromNode(entry.tree), rootBindings, rootMap)
		}
		if referencedNames == nil {
			rootSelection = nil
		}
		env := normalizeExpressionEnvironmentForProjectionWithRootSelectionAndNames(
			ctx, environment, viewCache, body, rootSelection, referencedNames, bindingNames,
		)
		if validationErr := rejectUnavailableProjectionBindings(body, compiler.ExpressionUnavailableBindingNames(ctx), env); validationErr != nil {
			return nil, xerr.Validation(validationErr.Error())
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
	entries       *lru.Cache[string, projectionProgramEntry]
	rootPathPlans *lru.Cache[string, projectionRootPathPlan]
}

type projectionProgramEntry struct {
	program         *vm.Program
	referencedNames map[string]struct{}
	tree            ast.Node
}

// Dynamic projection bodies and input binding sets must not grow these
// process-lifetime caches without bound. At the cap the least recently used
// entry is evicted, so later projections still compile and retain their program.
const maxCachedProjectionEntries = 256

func newProgramCache() *programCache {
	return &programCache{
		entries:       lru.New[string, projectionProgramEntry](maxCachedProjectionEntries),
		rootPathPlans: lru.New[string, projectionRootPathPlan](maxCachedProjectionEntries),
	}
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

func (c *programCache) compileWithOptions(
	raw string,
	visibleNames map[string]struct{},
	pipelineInputNames map[string]struct{},
	bindingNames map[string]struct{},
	sourceRewrite func(string) string,
	options ...expr.Option,
) (*vm.Program, error) {
	source, err := buildProgramSourceWithScopes(raw, visibleNames, bindingNames, pipelineInputNames)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(raw), err))
	}
	if sourceRewrite != nil {
		source = sourceRewrite(source)
	}
	entry, err := c.compileSource(source, options...)
	if err != nil {
		return nil, xerr.Validation(fmt.Sprintf("projection %q: %v", strings.TrimSpace(raw), err))
	}
	return entry.program, nil
}

func (c *programCache) compileSource(source string, options ...expr.Option) (projectionProgramEntry, error) {
	if options == nil {
		options = []expr.Option{expr.AllowUndefinedVariables(), spreadMergeOption}
	}
	// Visible input keys only influence the generated source. Caching by that
	// source means dynamic payload keys cannot create unique program entries or
	// permanently disable the cache after enough distinct key shapes arrive.
	if cached, exists := c.entries.Get(source); exists {
		return cached, nil
	}
	program, err := compiler.CompileExpression(source, options...)
	if err != nil {
		return projectionProgramEntry{}, err
	}
	tree, err := parser.Parse(source)
	if err != nil {
		return projectionProgramEntry{}, err
	}

	entry := projectionProgramEntry{program: program, referencedNames: expressionReferencedIdentifiers(program), tree: tree.Node}
	c.entries.Put(source, entry)
	return entry, nil
}

func projectionLexicalBindingNameSet(ctx context.Context) map[string]struct{} {
	names := compiler.ExpressionBindingNames(ctx)
	unavailable := compiler.ExpressionUnavailableBindingNames(ctx)
	if len(names) == 0 && len(unavailable) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(names)+len(unavailable))
	for _, group := range [][]string{names, unavailable} {
		for _, name := range group {
			set[name] = struct{}{}
		}
	}
	return set
}

// buildEnv marks the input root for one-pass view normalization.
func buildEnv(input any) map[string]any {
	return map[string]any{expressionRootName: expressionEnvironmentRoot{value: input}}
}
