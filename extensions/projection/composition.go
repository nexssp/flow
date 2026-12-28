package projection

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

// composedProjection keeps Flow values as real AST children. The surrounding
// object stays an expr-lang expression, including its lazy conditional semantics.
type composedProjection struct {
	raw       string
	sourceRaw string
	sourceMap []int
	bindings  []projectionBinding
	functions *FunctionSet
	pos       compiler.Position
	ctxName   string
}

func (*composedProjection) ProjectionOutput() {}

type projectionBinding struct {
	name string
	node compiler.Expr
}

func (*composedProjection) Node() {}

func (p *composedProjection) Children() []compiler.Expr {
	children := make([]compiler.Expr, len(p.bindings))
	for i, binding := range p.bindings {
		children[i] = binding.node
	}
	return children
}

// RewriteCompileTimeExpressions updates the expression that projection analysis and building consume.
func (p *composedProjection) RewriteCompileTimeExpressions(rewrite func(string, compiler.Position) (string, error)) error {
	previous := p.raw
	raw, err := rewrite(p.raw, p.pos)
	if err != nil {
		return err
	}
	p.sourceMap = remapProjectionSourceOffsets(previous, raw, p.sourceMap)
	p.raw = raw
	return nil
}

func (p *composedProjection) Analyze(resolver compiler.CapabilityResolver) error {
	for _, binding := range p.bindings {
		if err := binding.node.Analyze(resolver); err != nil {
			return err
		}
	}
	return nil
}

func (p *composedProjection) AnalyzeTypes(ctx compiler.TypeAnalysisContext) (compiler.TypeDescriptor, error) {
	flowBindings := make([]projectionBindingType, 0, len(p.bindings))
	for _, binding := range p.bindings {
		output, err := compiler.AnalyzeTypedExpression(ctx, binding.node)
		if err != nil {
			return compiler.TypeDescriptor{}, err
		}
		flowBindings = append(flowBindings, projectionBindingType{name: binding.name, typeOf: output})
	}
	return analyzeProjectionTypes(p.raw, p.pos, ctx, p.functions, flowBindings, p.ctxName)
}

func (*composedProjection) DescribeActionGraph() compiler.ActionGraphDescription {
	return compiler.ActionGraphDescription{Kind: "projection", Name: "projection.project"}
}

func (p *composedProjection) expressionContextName() string {
	if p.ctxName != "" {
		return p.ctxName
	}
	if p.functions != nil {
		return p.functions.contextNameFor(p.raw)
	}
	return ""
}

func (p *composedProjection) expressionOptions(contextName string) ([]expr.Option, error) {
	options := []expr.Option{expr.AllowUndefinedVariables(), spreadMergeOption}
	if contextName != "" {
		options = append([]expr.Option{expr.Env(map[string]any{contextName: context.Background()})}, options...)
	}
	if p.functions == nil {
		return options, nil
	}
	if err := p.functions.prepare(); err != nil {
		return nil, err
	}
	functionOptions, err := p.functions.expressionOptions()
	if err != nil {
		return nil, err
	}
	return append(options, functionOptions...), nil
}

//nolint:gocyclo // Compiles the projection once and assembles its runtime bindings.
func (p *composedProjection) Build(ctx context.Context, bCtx *compiler.BuildContext) (action.AnyAction, error) {
	contextName := p.expressionContextName()
	//nolint:contextcheck // Function callbacks receive the runtime context through a hidden expression argument.
	options, err := p.expressionOptions(contextName)
	if err != nil {
		return nil, err
	}
	viewCache := newExpressionViewTypeCache()
	children := make([]action.IntrospectionChild, 0, len(p.bindings))
	for _, binding := range p.bindings {
		child, err := binding.node.Build(ctx, bCtx)
		if err != nil {
			return nil, err
		}
		options = append(options, expr.Function(binding.name, func(params ...any) (any, error) { //nolint:contextcheck // Execution context is supplied by compiler.RunExpression, never the build context.
			callCtx, ok := params[0].(context.Context)
			if !ok {
				return nil, xerr.Internal("projection: missing execution context")
			}
			value, err := action.InvokeAny(callCtx, child, params[1])
			if err != nil {
				return nil, err
			}
			return expressionValueViewWithCache(value, viewCache), nil
		}))
		if bCtx.Introspect {
			children = append(children, action.IntrospectionChild{Node: child, Relation: "value", Role: "value"})
		}
	}
	programs := newProgramCache()
	rewriteFunctions := func(source string) string {
		if p.functions != nil {
			source, _ = p.functions.rewriteCallsWithContext(source, contextName)
		}
		return source
	}
	compiled := action.New("projection.project", func(callCtx context.Context, input any) (any, error) {
		if contextErr := callCtx.Err(); contextErr != nil {
			return nil, contextErr
		}
		pipelineInputNames := compiler.ExpressionPipelineInputBindingNames(callCtx)
		bindingNames := projectionLexicalBindingNameSet(callCtx)
		environment := compiler.MergeSymbolNamespaces(callCtx, buildEnv(input))
		visibleNames := projectionRuntimeVisibleNames(callCtx)
		for name := range environment {
			visibleNames[name] = struct{}{}
		}
		for _, name := range compiler.ExpressionUnavailableBindingNames(callCtx) {
			visibleNames[name] = struct{}{}
		}
		var conflictRootBindings projectionRuntimeRootBindings
		hasMapRoot := false
		if root, ok := environment[expressionRootName].(expressionEnvironmentRoot); ok {
			if rootMap, ok := root.value.(map[string]any); ok {
				rootBindings, protectedRootBindings := expressionRootMapBindingSets(rootMap, bindingNames)
				conflictRootBindings = projectionRuntimeRootBindings{visible: rootBindings, protected: protectedRootBindings}
				hasMapRoot = true
			}
			for name := range expressionRootVisibleBindingNames(root.value, bindingNames) {
				visibleNames[name] = struct{}{}
			}
		}
		if contextName != "" {
			visibleNames[contextName] = struct{}{}
		}
		program, compileErr := programs.compileWithOptions(
			p.raw,
			visibleNames,
			pipelineInputNames,
			bindingNames,
			rewriteFunctions,
			options...,
		)
		if compileErr != nil {
			return nil, compileErr
		}
		referencedNames := expressionReferencedIdentifiers(program)
		env := normalizeExpressionEnvironmentForProjectionWithRootSelectionAndNames(
			callCtx, environment, viewCache, p.raw, nil, referencedNames, bindingNames,
		)
		if contextName != "" {
			env[contextName] = callCtx
		}
		conflictInput := env[expressionRootName]
		if hasMapRoot {
			conflictInput = conflictRootBindings
		}
		if conflictErr := rejectRuntimeProjectionBindingConflict(callCtx, p.raw, conflictInput); conflictErr != nil {
			return nil, conflictErr
		}
		if err := rejectUnavailableProjectionBindings(p.raw, compiler.ExpressionUnavailableBindingNames(callCtx), env); err != nil {
			return nil, xerr.Validation(err.Error())
		}
		out, runErr := compiler.RunExpression(callCtx, program, env)
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
				return nil, runErr
			}
			if isProjectionMemoryBudgetError(runErr) {
				return nil, newProjectionMemoryBudgetError(runErr)
			}
			appErr, classified := errors.AsType[*xerr.AppError](runErr)
			if classified && appErr != nil {
				return nil, runErr
			}
			return nil, xerr.BadRequest(projectionEvaluationMessage(p.raw), runErr)
		}
		return out, nil
	}).Build()
	return compiler.TrackActionComposition(bCtx, compiled, action.IntrospectionComposition{
		Kind: "projection", Children: children,
	}), nil
}

// parseProjectionBody walks the original parser, not a second grammar. A Flow
// primary in value position is parsed by its registered extension, preserving
// source positions, inherited modifiers, capability discovery and nested syntax.
func parseProjectionBody(p *compiler.Parser, closeIndex int, pos compiler.Position, functions *FunctionSet) (compiler.Expr, error) {
	src := p.Src()
	start := p.Cur().Offset + 1
	cursor := start
	var rewritten strings.Builder
	var sourceMap []int
	appendSource := func(from, to int) {
		rewritten.WriteString(src[from:to])
		for sourceIndex := from; sourceIndex < to; sourceIndex++ {
			sourceMap = append(sourceMap, sourceIndex-start)
		}
	}
	var bindings []projectionBinding
	prefix := "__flow_projection_"
	for strings.Contains(src[start:closeIndex], prefix) {
		prefix += "_"
	}
	ctxName := prefix + "context__"
	p.Next() // opening brace
	for p.Cur().Type != compiler.TokEOF && p.Cur().Offset < closeIndex {
		if !isFlowValue(p) {
			p.Next()
			continue
		}
		valueStart := p.Cur().Offset
		// Only consume the primary and its policy modifiers here. Expr-lang
		// retains ownership of the surrounding ternary, arithmetic and calls.
		node, err := p.ParseExpr(int(^uint(0) >> 1))
		if err != nil {
			return nil, err
		}
		end := p.Cur().Offset
		if end > closeIndex {
			return nil, p.Fail(p.Cur().Line, "projection: Flow value crosses object boundary")
		}
		name := fmt.Sprintf("%svalue_%d__", prefix, len(bindings))
		appendSource(cursor, valueStart)
		placeholder := fmt.Sprintf("%s(%s, __root__)", name, ctxName)
		rewritten.WriteString(placeholder)
		for range len(placeholder) {
			sourceMap = append(sourceMap, valueStart-start)
		}
		// Keep subsequent diagnostics aligned with the original file.
		for sourceIndex := valueStart; sourceIndex < end; sourceIndex++ {
			if src[sourceIndex] == '\n' {
				rewritten.WriteByte('\n')
				sourceMap = append(sourceMap, sourceIndex-start)
			}
		}
		bindings = append(bindings, projectionBinding{name: name, node: node})
		cursor = end
	}
	appendSource(cursor, closeIndex)
	if p.Cur().Type == compiler.TokRBrace && p.Cur().Offset == closeIndex {
		p.Next()
	}
	rewrittenSource := rewritten.String()
	raw, err := p.ExpandArgumentMap(rewrittenSource)
	if err != nil {
		return nil, err
	}
	sourceMap = remapProjectionSourceOffsets(rewrittenSource, raw, sourceMap)
	raw = stripProjectionComments(raw)
	if len(bindings) == 0 && functions == nil {
		projection := &compiler.ProjectionExpr{
			Raw:                  raw,
			Pos:                  pos,
			StaticValueExtractor: staticProjectionObjectValues,
		}
		projection.TypeCheck = func(ctx compiler.TypeAnalysisContext) (compiler.TypeDescriptor, error) {
			return analyzeProjectionTypes(projection.Raw, pos, ctx, nil, nil, "")
		}
		return projection, nil
	}
	return &composedProjection{
		raw:       raw,
		sourceRaw: src[start:closeIndex],
		sourceMap: sourceMap,
		bindings:  bindings,
		functions: functions,
		pos:       pos,
		ctxName:   ctxName,
	}, nil
}

// GeneratedProjectionSource returns the parser-prepared expression source and
// position for a function-enabled projection. The builder can lower this form
// directly when it has no embedded Flow-value bindings.
func GeneratedProjectionSource(expression compiler.Expr) (raw string, position compiler.Position, hasBindings, ok bool) {
	projection, ok := expression.(*composedProjection)
	if !ok {
		return "", compiler.Position{}, false, false
	}
	return projection.raw, projection.pos, len(projection.bindings) != 0, true
}

// GeneratedProjectionBinding names one Flow value embedded in a composed
// projection expression.
type GeneratedProjectionBinding struct {
	Name string
	Node compiler.Expr
}

// GeneratedProjectionSourceBindings returns the ordered Flow values embedded
// in a composed projection, matching the function names left in its raw source.
func GeneratedProjectionSourceBindings(expression compiler.Expr) ([]GeneratedProjectionBinding, bool) {
	projection, ok := expression.(*composedProjection)
	if !ok {
		return nil, false
	}
	bindings := make([]GeneratedProjectionBinding, len(projection.bindings))
	for i, binding := range projection.bindings {
		bindings[i] = GeneratedProjectionBinding{Name: binding.name, Node: binding.node}
	}
	return bindings, true
}

func remapProjectionSourceOffsets(previous, current string, sourceMap []int) []int {
	if len(sourceMap) != len(previous) {
		return nil
	}
	if previous == current {
		return sourceMap
	}
	prefix := 0
	for prefix < len(previous) && prefix < len(current) && previous[prefix] == current[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(previous)-prefix && suffix < len(current)-prefix &&
		previous[len(previous)-suffix-1] == current[len(current)-suffix-1] {
		suffix++
	}
	remapped := make([]int, len(current))
	copy(remapped, sourceMap[:prefix])
	anchor := 0
	if prefix < len(sourceMap) {
		anchor = sourceMap[prefix]
	} else if prefix > 0 {
		anchor = sourceMap[prefix-1]
	}
	for index := prefix; index < len(current)-suffix; index++ {
		remapped[index] = anchor
	}
	copy(remapped[len(current)-suffix:], sourceMap[len(previous)-suffix:])
	return remapped
}

func isFlowValue(p *compiler.Parser) bool {
	if p.Cur().Type != compiler.TokIdent {
		return false
	}
	switch p.Cur().Lit {
	case "if":
		return p.Peek(1).Type == compiler.TokLParen
	case "parallel", "race":
		return p.Peek(1).Type == compiler.TokLBrace
	case "match":
		return p.Peek(1).Type == compiler.TokLParen || p.Peek(1).Type == compiler.TokLBrace
	default:
		return false
	}
}
