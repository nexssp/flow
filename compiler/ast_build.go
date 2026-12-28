package compiler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/builtin"
	"github.com/expr-lang/expr/parser"
	"github.com/nexssp/kernel/action"
	kernelstream "github.com/nexssp/kernel/stream"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfile"

	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/internal/identifier"
	"github.com/nexssp/flow/internal/maputil"
)

func (*Atom) Analyze(CapabilityResolver) error { return nil }

func (a *Atom) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	if a == nil || strings.TrimSpace(a.Name) == "" {
		return nil, xerr.Validation("atom name is empty")
	}
	if bCtx.Resolver == nil {
		return nil, xerr.Internal("build: capability resolver is nil")
	}
	resolveConfigRefsInAtom(ctx, a)
	resolveSymbolsInAtom(ctx, a)
	if a.SourceModifiers == nil && len(a.Modifiers) != 0 {
		a.SourceModifiers = append([]string(nil), a.Modifiers...)
		a.SourceModifierValues = append([]ModifierValue(nil), a.ModifierValues...)
	}
	if err := compileArgumentExpressions(a, bCtx); err != nil {
		return nil, err
	}

	act, ok := bCtx.Resolver.Action(a.Name)
	if !ok {
		return nil, NewUnresolvedCapabilityError(a.Name, xerr.NotFound("capability "+a.Name+" not registered"))
	}
	isolateInput := actionIsolatesInput(act)
	if a.ConfigInject {
		return nil, xerr.Validation(
			"@config injection marker is supported only for stream sources and operators; use explicit @config.KEY values for unary actions")
	}

	strict := (strictFromCtx(ctx) || hasModifier(a.Modifiers, "strict")) &&
		!hasModifier(a.Modifiers, "lenient")
	if strict {
		if typed, ok := act.(action.TypedPayload); ok && typed.ReqPayload() != nil {
			// Advisors may wrap typed actions in an any/any builder; attach the
			// validation hook first so it still sees the coerced typed request.
			act = act.CloneWithHooks(strictHook())
		}
	}

	act, err := runAtomAdvisers(a, act, bCtx, bCtx.Advisers)
	if err != nil {
		return nil, err
	}

	return finalizeAtomAction(a, bCtx, act, isolateInput)
}

func compileArgumentExpressions(atom *Atom, bCtx *BuildContext) error {
	compileValue := func(value *Value) error { return compileArgumentValue(value, atom.Pos, bCtx) }
	if err := compileValue(atom.DirectInput); err != nil {
		return err
	}
	for _, value := range atom.Args {
		if err := compileValue(value); err != nil {
			return err
		}
	}
	for _, value := range atom.ArgSpreads {
		if err := compileValue(value); err != nil {
			return err
		}
	}
	return nil
}

func compileArgumentValue(value *Value, position Position, bCtx *BuildContext) error {
	if value == nil {
		return nil
	}
	switch value.Kind {
	case ValueExpression:
		if value.Program != nil {
			return nil
		}
		program, err := bCtx.CompileExpression(value.Expression, position)
		if err != nil {
			return SourceError(position, "argument-map expression %q: %v", value.Expression, err)
		}
		value.Program = program
	case ValueMap:
		for _, spread := range value.Spreads {
			if err := compileArgumentValue(spread, position, bCtx); err != nil {
				return err
			}
		}
		for _, entry := range value.Map {
			if err := compileArgumentValue(entry.Value, position, bCtx); err != nil {
				return err
			}
		}
	case ValueSlice:
		for _, element := range value.Slice {
			if err := compileArgumentValue(element, position, bCtx); err != nil {
				return err
			}
		}
	case ValueString, ValueBare, ValueNumber, ValueBool, ValueNull, ValueRef, ValueTyped:
	}
	return nil
}

func (p *PipeExpr) Analyze(r CapabilityResolver) error {
	nodes := flattenPipe(p)
	bindings := make(map[string]struct{})
	for _, node := range nodes {
		_, binding := unwrapBinding(node)
		if binding == nil {
			continue
		}
		if err := ValidateExpressionBindingName(binding.Name); err != nil {
			return SourceError(binding.Pos, "%v", err)
		}
		if _, exists := bindings[binding.Name]; exists {
			return SourceError(binding.Pos, "duplicate pipeline binding %q", binding.Name)
		}
		bindings[binding.Name] = struct{}{}
	}
	if idx, _ := findBoundary(nodes); idx >= 0 {
		return analyzeStreamSegment(r, nodes[:idx])
	}
	for _, node := range nodes {
		inner, _ := unwrapBinding(node)
		if err := inner.Analyze(r); err != nil {
			return err
		}
	}
	for i := 1; i < len(nodes); i++ {
		leftExpr, _ := unwrapBinding(nodes[i-1])
		rightExpr, _ := unwrapBinding(nodes[i])
		left, leftOK := contractForExpr(r, leftExpr)
		right, rightOK := contractForExpr(r, rightExpr)
		if !leftOK || !rightOK {
			continue
		}
		if err := requireCompatible(left.Output, right.Input, left.Name, right.Name); err != nil {
			return err
		}
	}
	return nil
}

func (p *PipeExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	nodes := flattenPipe(p)

	idx, spec := findBoundary(nodes)
	if idx < 0 {
		if len(nodes) > 0 {
			headExpr, _ := unwrapBinding(nodes[0])
			if head, ok := headExpr.(*Atom); ok {
				if _, isStream := bCtx.Resolver.Stream(head.Name); isStream {
					if collect, found := BoundaryByName("collect"); found {
						return buildSegmented(ctx, bCtx, nodes, len(nodes), collect)
					}
				}
			}
		}
		left, err := p.L.Build(ctx, bCtx)
		if err != nil {
			return nil, err
		}
		right, err := p.R.Build(ctx, bCtx)
		if err != nil {
			return nil, err
		}
		return inspectBuiltPair(bCtx, ComposedPipe(left, right), IntrospectionKindSequence,
			action.IntrospectionChild{Node: left, Relation: IntrospectionKindSequence, Role: "left"},
			action.IntrospectionChild{Node: right, Relation: IntrospectionKindSequence, Role: "right"}), nil
	}

	return buildSegmented(ctx, bCtx, nodes, idx, spec)
}

func flattenPipe(e Expr) []Expr {
	if p, ok := e.(*PipeExpr); ok {
		return append(flattenPipe(p.L), p.R)
	}
	return []Expr{e}
}

func rebuildPipe(nodes []Expr) Expr {
	if len(nodes) == 0 {
		return nil
	}
	e := nodes[0]
	for _, n := range nodes[1:] {
		e = &PipeExpr{L: e, R: n}
	}
	return e
}

func findBoundary(nodes []Expr) (int, BoundarySpec) {
	for i, n := range nodes {
		n, _ = unwrapBinding(n)
		atom, ok := n.(*Atom)
		if !ok {
			continue
		}
		if spec, ok := BoundaryByName(atom.Name); ok {
			return i, spec
		}
	}
	return -1, BoundarySpec{}
}

func buildSegmented(
	ctx context.Context,
	bCtx *BuildContext,
	nodes []Expr,
	idx int,
	spec BoundarySpec,
) (action.AnyAction, error) {
	if idx == 0 {
		return nil, xerr.Validation(
			"boundary " + spec.Name + " cannot appear at the start of a pipeline; " +
				"it needs a stream source on its left")
	}

	leftNodes := nodes[:idx]
	for _, node := range leftNodes {
		if _, binding := unwrapBinding(node); binding != nil {
			return nil, xerr.Validation("pipeline bindings are not supported on stream sources or operators before a stream boundary")
		}
	}
	var boundaryBinding *BindingExpr
	if idx < len(nodes) {
		_, boundaryBinding = unwrapBinding(nodes[idx])
	}
	var rightNodes []Expr
	if idx < len(nodes) {
		rightNodes = nodes[idx+1:]
	}

	for _, n := range rightNodes {
		if atom, ok := n.(*Atom); ok {
			if _, isBoundary := BoundaryByName(atom.Name); isBoundary {
				return nil, xerr.Validation(
					"only one stream boundary per pipeline is supported; " +
						atom.Name + " follows " + spec.Name)
			}
		}
	}

	stream, err := buildStreamSource(ctx, bCtx, leftNodes)
	if err != nil {
		return nil, err
	}

	var consumer action.AnyAction = spec.Consume(stream).Build()
	if boundaryBinding != nil {
		consumer, err = buildBindingAction(bCtx, boundaryBinding, consumer)
		if err != nil {
			return nil, err
		}
	}

	if len(rightNodes) == 0 {
		program := action.Dynamic(consumer).Build()
		return inspectBuiltChild(bCtx, program, "stream_consumer", action.IntrospectionChild{
			Node: stream, Relation: "consumes", Role: "stream",
		}), nil
	}

	rightAct, err := rebuildPipe(rightNodes).Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}

	consumerAction := inspectBuiltChild(bCtx, consumer, "stream_consumer", action.IntrospectionChild{
		Node: stream, Relation: "consumes", Role: "stream",
	})
	return inspectBuiltPair(bCtx, ComposedPipe(consumerAction, rightAct), "sequence",
		action.IntrospectionChild{Node: consumerAction, Relation: "sequence", Role: "left"},
		action.IntrospectionChild{Node: rightAct, Relation: "sequence", Role: "right"}), nil
}

func unwrapBinding(expr Expr) (Expr, *BindingExpr) {
	binding, ok := expr.(*BindingExpr)
	if !ok {
		return expr, nil
	}
	return binding.Inner, binding
}

func (b *BindingExpr) Analyze(r CapabilityResolver) error {
	if b == nil || b.Inner == nil {
		return xerr.Validation("pipeline binding has no preceding expression")
	}
	if err := ValidateExpressionBindingName(b.Name); err != nil {
		return SourceError(b.Pos, "%v", err)
	}
	return b.Inner.Analyze(r)
}

func (b *BindingExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	if b == nil || b.Inner == nil {
		return nil, xerr.Validation("pipeline binding has no preceding expression")
	}
	inner, err := b.Inner.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	return buildBindingAction(bCtx, b, inner)
}

func buildBindingAction(bCtx *BuildContext, binding *BindingExpr, inner action.AnyAction) (action.AnyAction, error) {
	if err := ValidateExpressionBindingName(binding.Name); err != nil {
		return nil, SourceError(binding.Pos, "%v", err)
	}
	wrapped := action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, request any) (any, error) {
			if !HasExpressionScope(ctx) {
				ctx = WithExpressionScope(ctx, request)
			}
			output, err := next(ctx, request)
			if err != nil {
				MarkExpressionBindingUnavailable(ctx, binding.Name)
				return nil, err
			}
			if err := BindExpressionValue(ctx, binding.Name, output); err != nil {
				return nil, xerr.Validation(err.Error())
			}
			return output, nil
		}
	}).Build()
	return inspectBuiltChild(bCtx, wrapped, "pipeline_binding", action.IntrospectionChild{
		Node: inner, Relation: "binds", Role: "output", Label: binding.Name,
	}), nil
}

func atomStreamParams(ctx context.Context, atom *Atom) (map[string]any, error) {
	params := ModifiersToMap(atom.Modifiers)
	if len(atom.Params) > 0 {
		if params == nil {
			params = make(map[string]any, len(atom.Params))
		}
		for key, value := range atom.Params {
			if _, exists := params[key]; !exists {
				params[key] = value
			}
		}
	}
	for key, value := range atom.ParamValues {
		if params == nil {
			params = make(map[string]any, len(atom.ParamValues))
		}
		params[key] = value
	}
	if len(atom.Args) > 0 {
		if params == nil {
			params = make(map[string]any, len(atom.Args))
		}
		for key, value := range atom.Args {
			if _, exists := params[key]; !exists {
				resolved, err := resolveValue(ctx, value, nil)
				if err != nil {
					return nil, err
				}
				params[key] = resolved
			}
		}
	}
	spreads, err := resolveArgumentSpreads(ctx, nil, atom)
	if err != nil {
		return nil, err
	}
	for key, value := range spreads {
		if _, exists := params[key]; !exists {
			params[key] = value
		}
	}
	return params, nil
}

func atomStreamParamsRuntime(ctx context.Context, atom *Atom, request any) (map[string]any, error) {
	params := ModifiersToMap(atom.Modifiers)
	if len(atom.Params) > 0 {
		if params == nil {
			params = make(map[string]any, len(atom.Params))
		}
		for key, value := range atom.Params {
			if _, exists := params[key]; !exists {
				params[key] = value
			}
		}
	}
	for key, value := range atom.ParamValues {
		if params == nil {
			params = make(map[string]any, len(atom.ParamValues))
		}
		params[key] = value
	}
	state, _ := request.(map[string]any)
	for key, value := range atom.Args {
		if _, exists := params[key]; exists {
			continue
		}
		resolved, err := resolveValue(ctx, value, state)
		if err != nil {
			return nil, err
		}
		if params == nil {
			params = make(map[string]any, len(atom.Args))
		}
		params[key] = resolved
	}
	spreads, err := resolveArgumentSpreads(ctx, state, atom)
	if err != nil {
		return nil, err
	}
	for key, value := range spreads {
		if _, exists := params[key]; !exists {
			if params == nil {
				params = make(map[string]any, len(spreads))
			}
			params[key] = value
		}
	}
	return params, nil
}

func atomHasRuntimeArgument(atom *Atom) bool {
	for _, value := range atom.Args {
		if valueHasRuntimeExpression(value) {
			return true
		}
	}
	return slices.ContainsFunc(atom.ArgSpreads, valueHasRuntimeExpression)
}

func valueHasRuntimeExpression(value *Value) bool {
	if value == nil {
		return false
	}
	switch value.Kind {
	case ValueExpression, ValueRef:
		return true
	case ValueMap:
		return slices.ContainsFunc(value.Spreads, valueHasRuntimeExpression) ||
			slices.ContainsFunc(value.Map, func(entry MapEntry) bool {
				return valueHasRuntimeExpression(entry.Value)
			})
	case ValueSlice:
		return slices.ContainsFunc(value.Slice, valueHasRuntimeExpression)
	case ValueString, ValueBare, ValueNumber, ValueBool, ValueNull, ValueTyped:
		return false
	}
	return false
}

func buildStreamSource(
	ctx context.Context,
	bCtx *BuildContext,
	nodes []Expr,
) (action.AnyStreamAction, error) {
	if len(nodes) == 0 {
		return nil, xerr.Validation("stream segment is empty")
	}

	headAtom, ok := nodes[0].(*Atom)
	if !ok {
		return nil, xerr.Internal("stream segment must begin with an atom")
	}

	resolveConfigRefsInAtom(ctx, headAtom)
	resolveSymbolsInAtom(ctx, headAtom)

	src, ok := bCtx.Resolver.Stream(headAtom.Name)
	if !ok {
		return nil, xerr.NotFound(headAtom.Name + " is not a registered stream source")
	}

	if err := compileArgumentExpressions(headAtom, bCtx); err != nil {
		return nil, err
	}
	headParams, err := atomStreamParams(ctx, headAtom)
	if err != nil {
		return nil, err
	}
	if headAtom.ConfigInject {
		cfg, _ := compileConfigFromCtx(ctx)
		headParams, err = injectConfigIntoParams(headParams, src.ReqPayload(), cfg)
		if err != nil {
			return nil, xerr.Validation("stream source "+headAtom.Name+": "+err.Error(), err)
		}
	}
	if len(headParams) > 0 {
		src = &configuredSource{inner: src, cfg: headParams}
	}

	plans := make([]streamOperatorPlan, 0, len(nodes)-1)
	for _, n := range nodes[1:] {
		atom, ok := n.(*Atom)
		if !ok {
			return nil, xerr.Internal("stream segment only accepts atoms after the head")
		}

		resolveConfigRefsInAtom(ctx, atom)
		resolveSymbolsInAtom(ctx, atom)
		if err := compileArgumentExpressions(atom, bCtx); err != nil {
			return nil, err
		}

		named, ok := bCtx.Resolver.Operator(atom.Name)
		if !ok {
			return nil, xerr.NotFound(atom.Name + " is not a registered stream operator")
		}

		plan := streamOperatorPlan{name: named.Name}
		if !atom.ConfigInject && atomHasRuntimeArgument(atom) {
			operatorAtom := atom
			plan.build = func(runCtx context.Context, request any) (action.StreamOperator, error) {
				params, err := atomStreamParamsRuntime(runCtx, operatorAtom, request)
				if err != nil {
					return nil, err
				}
				return named.Build(params)
			}
		} else {
			params, err := atomStreamParams(ctx, atom)
			if err != nil {
				return nil, err
			}
			if atom.ConfigInject {
				cfg, _ := compileConfigFromCtx(ctx)
				params, err = injectConfigIntoParams(params, named.ConfigType, cfg)
				if err != nil {
					return nil, xerr.Validation("operator "+atom.Name+": "+err.Error(), err)
				}
			}
			op, err := named.Build(params)
			if err != nil {
				return nil, xerr.Validation("operator "+atom.Name+": "+err.Error(), err)
			}
			plan.build = func(context.Context, any) (action.StreamOperator, error) { return op, nil }
		}
		plans = append(plans, plan)
	}

	return newPipelineStreamFromPlans(src.Describe().Name, src, plans), nil
}

func analyzeStreamSegment(resolver CapabilityResolver, nodes []Expr) error {
	if len(nodes) < 1 {
		return nil
	}
	previous, ok := contractForExpr(resolver, nodes[0])
	if !ok || !previous.Output.Stream {
		return nil
	}
	for _, node := range nodes[1:] {
		current, ok := contractForExpr(resolver, node)
		if !ok {
			continue
		}
		if err := requireCompatible(previous.Output, current.Input, previous.Name, current.Name); err != nil {
			return err
		}
		previous = current
	}
	return nil
}

type pipelineStream struct {
	name   string
	source action.AnyStreamAction
	plans  []streamOperatorPlan
}

type streamOperatorPlan struct {
	name  string
	build func(context.Context, any) (action.StreamOperator, error)
}

func newPipelineStream(name string, source action.AnyStreamAction, ops []action.StreamOperator) *pipelineStream {
	plans := make([]streamOperatorPlan, len(ops))
	for i, op := range ops {
		plans[i] = streamOperatorPlan{
			name: op.Name(),
			build: func(context.Context, any) (action.StreamOperator, error) {
				return op, nil
			},
		}
	}
	return newPipelineStreamFromPlans(name, source, plans)
}

func newPipelineStreamFromPlans(name string, source action.AnyStreamAction, plans []streamOperatorPlan) *pipelineStream {
	return &pipelineStream{name: name, source: source, plans: plans}
}

func (p *pipelineStream) Introspection() action.IntrospectionComposition {
	children := make([]action.IntrospectionChild, 0, len(p.plans)+1)
	if p.source != nil {
		meta := p.source.Describe()
		children = append(children, action.IntrospectionChild{
			Node:     &streamStage{meta: meta, kind: "stream_source"},
			Relation: "source", Role: "source",
		})
	}
	for _, plan := range p.plans {
		meta := &action.Meta{Name: plan.name, Tags: []string{"stream", "operator"}}
		children = append(children, action.IntrospectionChild{
			Node:     &streamStage{meta: meta, kind: "stream_operator"},
			Relation: "operator", Role: "operator", Label: plan.name,
		})
	}
	return action.IntrospectionComposition{
		Kind: "stream_pipeline", Opaque: true,
		Notes:    []string{"stream source parameters and operator configuration values are omitted"},
		Children: children,
	}
}

type streamStage struct {
	meta *action.Meta
	kind string
}

func (s *streamStage) Describe() *action.Meta { return s.meta }

func (s *streamStage) Introspection() action.IntrospectionComposition {
	return action.IntrospectionComposition{Kind: s.kind, Opaque: true}
}

var (
	_ action.AnyStreamAction       = (*pipelineStream)(nil)
	_ action.IntrospectionProvider = (*pipelineStream)(nil)
)

func (p *pipelineStream) Describe() *action.Meta {
	return &action.Meta{Name: p.name, Description: "composed stream"}
}

func (p *pipelineStream) ReqPayload() any { return p.source.ReqPayload() }
func (p *pipelineStream) ResPayload() any { return p.source.ResPayload() }

func (p *pipelineStream) GetBindings() []action.Binding {
	return append([]action.Binding(nil), p.source.GetBindings()...)
}

func (p *pipelineStream) GetAnyHooks() []action.AnyHook {
	return append([]action.AnyHook(nil), p.source.GetAnyHooks()...)
}

func (p *pipelineStream) AddAnyHook(hooks ...action.AnyHook) {
	p.source.AddAnyHook(hooks...)
}

func (p *pipelineStream) CloneWithHooks(hooks ...action.AnyHook) action.AnyStreamAction {
	return &pipelineStream{
		name:   p.name,
		source: p.source.CloneWithHooks(hooks...),
		plans:  append([]streamOperatorPlan(nil), p.plans...),
	}
}

func (p *pipelineStream) DoStreamAny(ctx context.Context, req any) (action.AnyStream, error) {
	up, err := p.source.DoStreamAny(ctx, req)
	if err != nil {
		return nil, err
	}
	up = action.AnyStream(kernelstream.WithContext[any](ctx)(iter.Seq2[any, error](up)))
	for _, plan := range p.plans {
		op, buildErr := plan.build(ctx, req)
		if buildErr != nil {
			return nil, xerr.Validation("stream "+p.name+": operator "+plan.name+": "+buildErr.Error(), buildErr)
		}
		op = BindStreamOperatorContext(ctx, op)
		up, err = op.Apply(up)
		if err != nil {
			return nil, xerr.Internal("stream "+p.name+": operator "+op.Name()+": "+err.Error(), err)
		}
	}
	return up, nil
}

type configuredSource struct {
	inner action.AnyStreamAction
	cfg   map[string]any
}

func (c *configuredSource) Describe() *action.Meta         { return c.inner.Describe() }
func (c *configuredSource) ReqPayload() any                { return c.inner.ReqPayload() }
func (c *configuredSource) ResPayload() any                { return c.inner.ResPayload() }
func (c *configuredSource) GetBindings() []action.Binding  { return c.inner.GetBindings() }
func (c *configuredSource) GetAnyHooks() []action.AnyHook  { return c.inner.GetAnyHooks() }
func (c *configuredSource) AddAnyHook(h ...action.AnyHook) { c.inner.AddAnyHook(h...) }
func (c *configuredSource) CloneWithHooks(h ...action.AnyHook) action.AnyStreamAction {
	return &configuredSource{inner: c.inner.CloneWithHooks(h...), cfg: c.cfg}
}

func (c *configuredSource) DoStreamAny(ctx context.Context, req any) (action.AnyStream, error) {
	merged := make(map[string]any, len(c.cfg)+8)
	maps.Copy(merged, c.cfg)
	if req != nil {
		requestFields, err := ConfiguredSourceRequestFields(req)
		if err != nil {
			return nil, xerr.Validation("configured stream source request: "+err.Error(), err)
		}
		maps.Copy(merged, requestFields)
	}
	return c.inner.DoStreamAny(ctx, merged)
}

// ConfiguredSourceRequestFields normalizes a configured source request into
// JSON-style fields shared by source execution and generated programs.
func ConfiguredSourceRequestFields(req any) (map[string]any, error) {
	if fields, ok := req.(map[string]any); ok {
		return fields, nil
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request %T: %w", req, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil, fmt.Errorf("request type %T must encode as a JSON object: %w", req, err)
	}
	return fields, nil
}

func (p *ParallelExpr) Analyze(r CapabilityResolver) error {
	for _, child := range p.Branches {
		if err := child.Analyze(r); err != nil {
			return err
		}
	}
	return nil
}

func (p *ParallelExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	flat := flattenParallel(p.Branches)
	branches := make([]action.AnyAction, len(flat))
	for i, child := range flat {
		act, err := child.Build(ctx, bCtx)
		if err != nil {
			return nil, err
		}
		branches[i] = WithParallelInputIsolationAction(WithChildExpressionScopeAction(act))
	}
	disambiguateParallelBranchKeys(branches, flat)
	program := action.ParallelAny("parallel", branches...).Build()
	if !bCtx.Introspect {
		return program, nil
	}
	children := make([]action.IntrospectionChild, 0, len(branches))
	for _, branch := range branches {
		label := ""
		if meta := branch.Describe(); meta != nil {
			label = meta.Name
		}
		children = append(children, action.IntrospectionChild{
			Node: branch, Relation: IntrospectionKindBranch, Role: IntrospectionKindBranch, Label: label,
		})
	}
	return action.WithComposition(program, action.IntrospectionComposition{
		Kind: "parallel", Children: children,
	}), nil
}

func disambiguateParallelBranchKeys(branches []action.AnyAction, expressions []Expr) {
	baseKeys := make([]string, len(branches))
	counts := make(map[string]int, len(branches))
	for i, branch := range branches {
		key := fmt.Sprintf("branch_%d", i)
		if _, directValue := expressions[i].(*ValueExpr); directValue {
			// `const` was the runtime generator name for these branches before
			// direct-value expressions replaced it. Keep the result-map contract
			// without restoring the removed runtime action.
			key = "const"
		} else if meta := branch.Describe(); meta != nil && meta.Name != "" {
			key = meta.Name
		}
		baseKeys[i] = key
		counts[key]++
	}

	used := make(map[string]struct{}, len(branches))
	for _, key := range baseKeys {
		if counts[key] == 1 {
			used[key] = struct{}{}
		}
	}

	occurrences := make(map[string]int)
	for i, key := range baseKeys {
		if counts[key] == 1 {
			continue
		}
		occurrences[key]++
		label := fmt.Sprintf("%s#%d", key, occurrences[key])
		for {
			if _, exists := used[label]; !exists {
				break
			}
			label += "#"
		}
		used[label] = struct{}{}
		branches[i] = &parallelLabeledAction{AnyAction: branches[i], name: label}
	}
}

type parallelLabeledAction struct {
	action.AnyAction
	name string
}

func (a *parallelLabeledAction) Describe() *action.Meta {
	meta := &action.Meta{Name: a.name}
	if original := a.AnyAction.Describe(); original != nil {
		*meta = *original
		meta.Name = a.name
	}
	return meta
}

func (a *parallelLabeledAction) Children() []action.AnyAction {
	if composite, ok := a.AnyAction.(action.Composite); ok {
		return composite.Children()
	}
	return nil
}

func (a *parallelLabeledAction) CloneWithHooks(hooks ...action.AnyHook) action.AnyAction {
	return &parallelLabeledAction{
		AnyAction: a.AnyAction.CloneWithHooks(hooks...),
		name:      a.name,
	}
}

func flattenParallel(nodes []Expr) []Expr {
	var out []Expr
	for _, node := range nodes {
		if p, ok := node.(*ParallelExpr); ok {
			out = append(out, flattenParallel(p.Branches)...)
			continue
		}
		out = append(out, node)
	}
	return out
}

func (f *FallbackExpr) Analyze(r CapabilityResolver) error {
	if err := f.L.Analyze(r); err != nil {
		return err
	}
	return f.R.Analyze(r)
}

func (f *FallbackExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	left, err := f.L.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	right, err := f.R.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	left = WithChildExpressionScopeAction(left)
	right = WithChildExpressionScopeAction(right)
	return inspectBuiltPair(bCtx, action.FirstSuccessAny("fallback", left, right).Build(), "fallback",
		action.IntrospectionChild{Node: left, Relation: "candidate", Role: "primary"},
		action.IntrospectionChild{Node: right, Relation: "candidate", Role: "fallback"}), nil
}

func (*ProjectionExpr) Analyze(CapabilityResolver) error { return nil }

func (p *ProjectionExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	return (&Atom{
		Name:                 "projection.project",
		Params:               map[string]string{"raw": p.Raw},
		Pos:                  p.Pos,
		preserveInputSecrets: p.TypeCheck != nil,
		ProjectionValidated:  p.Validated,
	}).Build(ctx, bCtx)
}

func (v *ValueExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	if v == nil || v.Value == nil {
		return nil, xerr.Validation("value expression is empty")
	}
	cfg, cliArgs := compileConfigFromCtx(ctx)
	resolveConfigRefsInValueWithMode(cfg, cliArgs, v.Value, preservesCLIReferences(ctx))
	resolveSymbolsInValue(ctx, v.Value)
	if err := compileArgumentValue(v.Value, v.Pos, bCtx); err != nil {
		return nil, err
	}
	program := action.New("value", func(runCtx context.Context, input any) (any, error) {
		value, err := resolveValue(runCtx, v.Value, input)
		if err != nil {
			if _, ok := PositionOf(err); v.Pos.File != "" && !ok {
				return nil, SourceError(v.Pos, "%w", secret.SanitizeError(err, input))
			}
			return nil, secret.SanitizeError(err, input)
		}
		// ValueExpr is a producer rather than a receiving boundary. Secret
		// validation remains the responsibility of the action that consumes it.
		return value, nil
	}).Build()
	return inspectBuiltAction(bCtx, program), nil
}

func (c *ConditionalExpr) Analyze(r CapabilityResolver) error {
	if err := c.Cond.Analyze(r); err != nil {
		return err
	}
	if err := c.Then.Analyze(r); err != nil {
		return err
	}
	if c.Else != nil {
		return c.Else.Analyze(r)
	}
	return nil
}

func (c *ConditionalExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	cond, err := c.Cond.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	thenBranch, err := c.Then.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	var elseBranch action.AnyAction
	if c.Else != nil {
		elseBranch, err = c.Else.Build(ctx, bCtx)
		if err != nil {
			return nil, err
		}
	}
	cond = WithChildExpressionScopeAction(cond)
	cond = normalizeConditionalCondition(cond, bCtx)
	thenBranch = WithChildExpressionScopeAction(thenBranch)
	if elseBranch != nil {
		elseBranch = WithChildExpressionScopeAction(elseBranch)
	}
	program := action.TernaryAny("conditional", cond, thenBranch, elseBranch).Build()
	if !bCtx.Introspect {
		return program, nil
	}
	children := []action.IntrospectionChild{
		{Node: cond, Relation: "predicate", Role: "condition"},
		{Node: thenBranch, Relation: "branch", Role: "then"},
	}
	composition := action.IntrospectionComposition{Kind: "conditional", Children: children}
	if elseBranch != nil {
		composition.Children = append(composition.Children, action.IntrospectionChild{
			Node: elseBranch, Relation: "branch", Role: "else",
		})
	} else {
		composition.Notes = []string{"else branch is absent; a false condition returns nil"}
	}
	return action.WithComposition(program, composition), nil
}

func normalizeConditionalCondition(inner action.AnyAction, bCtx *BuildContext) action.AnyAction {
	condition := action.Dynamic(inner).UseFirst(func(next action.Fn[any, any]) action.Fn[any, any] {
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
	return TrackActionComposition(bCtx, condition, action.IntrospectionComposition{
		Kind: "conditional_condition",
		Children: []action.IntrospectionChild{{
			Node: inner, Relation: IntrospectionKindWraps, Role: "condition",
		}},
	})
}

func (l *LoopExpr) Analyze(r CapabilityResolver) error {
	return l.Body.Analyze(r)
}

func (l *LoopExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	body, err := l.Body.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	prog, err := bCtx.CompileExpression(l.Until, l.Pos)
	if err != nil {
		return nil, xerr.Validation("loop: invalid condition "+l.Until, err)
	}
	program := action.New("loop", func(runCtx context.Context, input any) (any, error) {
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
			value, evalErr := prog.Evaluate(runCtx, output)
			if evalErr != nil {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q failed on turn %d", l.Until, turn), evalErr)
			}
			satisfied, ok := value.(bool)
			if !ok {
				return nil, xerr.Validation(fmt.Sprintf("loop [loop]: termination condition %q returned %T, want bool on turn %d", l.Until, value, turn))
			}
			if satisfied {
				return output, nil
			}
			current = output
		}
		return nil, xerr.Timeout("loop [loop]: exceeded 15 turns")
	}).Tag("loop", "dynamic").Build()
	if !bCtx.Introspect {
		return program, nil
	}
	return action.WithComposition(program, action.IntrospectionComposition{
		Kind: "loop", Opaque: true,
		Notes: []string{"termination predicate is closure-captured and omitted"},
		Children: []action.IntrospectionChild{{
			Node: body, Relation: "body", Role: "body",
		}},
	}), nil
}

func (*AssertExpr) Analyze(CapabilityResolver) error { return nil }

func (a *AssertExpr) Build(_ context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	prog, err := bCtx.CompileExpression(a.Condition, a.Pos)
	if err != nil {
		return nil, xerr.Validation("assert: invalid expression "+a.Condition, err)
	}
	var messageProgram ExpressionProgram
	if a.MessageExpression != "" {
		messageProgram, err = bCtx.CompileExpression(a.MessageExpression, a.Pos)
		if err != nil {
			return nil, xerr.Validation("assert: invalid message expression "+a.MessageExpression, err)
		}
	}
	program := action.New("assert", func(runCtx context.Context, input any) (any, error) {
		value, evalErr := prog.Evaluate(runCtx, input)
		passed, ok := value.(bool)
		if evalErr == nil && ok && passed {
			return input, nil
		}

		var failure string
		switch {
		case evalErr != nil:
			failure = fmt.Sprintf("condition %q could not be evaluated: %v", a.Condition, evalErr)
		case !ok:
			failure = fmt.Sprintf("condition %q returned %T, want bool", a.Condition, value)
		default:
			failure = fmt.Sprintf("condition %q evaluated false", a.Condition)
		}
		if a.Message != "" {
			return nil, xerr.Validation(a.Message)
		}
		if messageProgram != nil {
			messageValue, messageErr := messageProgram.Evaluate(runCtx, input)
			if messageErr != nil {
				return nil, xerr.Validation(fmt.Sprintf(
					"assert: %s; message expression %q could not be evaluated: %v",
					failure, a.MessageExpression, messageErr), messageErr)
			}
			message, isString := messageValue.(string)
			if !isString {
				return nil, xerr.Validation(fmt.Sprintf(
					"assert: %s; message expression %q returned %T, want string",
					failure, a.MessageExpression, messageValue))
			}
			if message != "" {
				return nil, xerr.Validation(message)
			}
		}
		return nil, xerr.Validation("assert: " + failure)
	}).Tag("guard", "assert").Build()
	return inspectBuiltComposition(bCtx, program,
		action.IntrospectionComposition{
			Kind: "assertion", Opaque: true,
			Notes: []string{"assertion predicate is closure-captured and omitted"},
		}), nil
}

func resolveConfigRefsInAtom(ctx context.Context, a *Atom) {
	cfg, cliArgs := compileConfigFromCtx(ctx)
	preserve := preservesCLIReferences(ctx)
	resolveConfigRefsInValueWithMode(cfg, cliArgs, a.DirectInput, preserve)
	for key, value := range a.Params {
		if preserve && isPreservedCLIReference(value) {
			continue
		}
		resolved := resolveConfigString(cfg, cliArgs, value)
		a.Params[key] = resolved
	}
	for _, value := range a.Args {
		resolveConfigRefsInValueWithMode(cfg, cliArgs, value, preserve)
	}
	for _, value := range a.ArgSpreads {
		resolveConfigRefsInValueWithMode(cfg, cliArgs, value, preserve)
	}
	for i, raw := range a.Modifiers {
		if preserve {
			if eq := strings.IndexByte(raw, '='); eq > 0 && isPreservedCLIReference(raw[eq+1:]) {
				continue
			}
		}
		a.Modifiers[i] = resolveConfigRefsInModifier(cfg, cliArgs, raw)
		if i < len(a.ModifierValues) {
			a.ModifierValues[i].Raw = a.Modifiers[i]
		}
	}
}

func resolveConfigRefsInModifier(cfg map[string]string, cliArgs []string, raw string) string {
	eq := strings.IndexByte(raw, '=')
	if eq <= 0 {
		return raw
	}
	value := raw[eq+1:]
	resolved := resolveConfigString(cfg, cliArgs, value)
	if resolved == value {
		return raw
	}
	return raw[:eq+1] + resolved
}

func hasInjections(a *Atom) bool {
	return a.DirectInput != nil ||
		len(a.Params) > 0 || len(a.Args) > 0 || len(a.ArgSpreads) > 0 ||
		a.Prompt != "" || len(a.Targets) > 0 || len(a.Excludes) > 0
}

func wrapWithInjections(inner action.AnyAction, a *Atom) action.AnyAction {
	return wrapWithPayloadBuilder(inner, a, buildPayload)
}

func wrapWithDirectInput(inner action.AnyAction, a *Atom) action.AnyAction {
	pos := a.Pos
	return action.New(a.Name, func(ctx context.Context, in any) (any, error) {
		state, _ := in.(map[string]any)
		value, err := resolveValue(ctx, a.DirectInput, state)
		if err != nil {
			if _, ok := PositionOf(err); pos.File != "" && !ok {
				return nil, SourceError(pos, "%w", err)
			}
			return nil, err
		}
		result, err := action.InvokeAny(ctx, inner, value)
		if err != nil {
			err = secret.SanitizeError(err, value)
			if _, ok := PositionOf(err); pos.File != "" && !ok {
				return nil, SourceError(pos, "%w", err)
			}
			return nil, err
		}
		return result, nil
	}).Build()
}

func wrapWithNamedPipelineArgs(inner action.AnyAction, a *Atom) action.AnyAction {
	return wrapWithPayloadBuilder(inner, a, buildExplicitArgumentsPayload)
}

func wrapWithExplicitArgumentPayload(inner action.AnyAction, a *Atom) action.AnyAction {
	return wrapWithPayloadBuilder(inner, a, buildExplicitArgumentsPayload)
}

func wrapWithPayloadBuilder(
	inner action.AnyAction,
	a *Atom,
	build func(context.Context, any, *Atom) (map[string]any, error),
) action.AnyAction {
	pos := a.Pos
	return action.New(a.Name, func(ctx context.Context, in any) (any, error) {
		payload, err := build(ctx, in, a)
		if err != nil {
			if _, ok := PositionOf(err); pos.File != "" && !ok {
				return nil, SourceError(pos, "%w", err)
			}
			return nil, err
		}
		res, err := action.InvokeAny(ctx, inner, payload)
		if err != nil {
			err = secret.SanitizeError(err, payload)
			// Attach pos to the error when not already tagged with that file.
			if _, ok := PositionOf(err); pos.File != "" && !ok {
				return nil, SourceError(pos, "%w", err)
			}
			return nil, err
		}
		return res, nil
	}).Build()
}

func wrapWithSourcePosition(inner action.AnyAction, a *Atom) action.AnyAction {
	if a.Pos.File == "" {
		return inner
	}
	return action.New(a.Name, func(ctx context.Context, in any) (any, error) {
		res, err := action.InvokeAny(ctx, inner, in)
		if err != nil {
			if _, ok := PositionOf(err); !ok {
				return nil, SourceError(a.Pos, "%w", err)
			}
			return nil, err
		}
		return res, nil
	}).Build()
}

func resolveConfigString(cfg map[string]string, cliArgs []string, value string) string {
	// Guard: only parse strings that declare an @ reference. Never touch raw projections or data.
	if !strings.HasPrefix(value, "@") {
		return value
	}

	// 1. Fallback operator: @flag.name ?? "default" or @arg.1 ?? 8080
	if left, right, ok := strings.Cut(value, "??"); ok {
		resolved := resolveConfigString(cfg, cliArgs, strings.TrimSpace(left))
		if resolved != "" {
			return resolved
		}
		return resolveConfigString(cfg, cliArgs, TrimQuotes(strings.TrimSpace(right)))
	}

	// 2. Compile-time configuration reference
	if key, ok := strings.CutPrefix(value, "@config."); ok {
		return cfg[key]
	}

	// 3. Command-line flag reference (--name=val or -name=val)
	if name, ok := strings.CutPrefix(value, "@flag."); ok {
		for _, arg := range cliArgs {
			for _, prefix := range []string{"--" + name + "=", "-" + name + "="} {
				if resolved, found := strings.CutPrefix(arg, prefix); found {
					return resolved
				}
			}
		}
		return ""
	}

	// 4. Positional CLI argument (@arg.1, @arg.2)
	if idxStr, ok := strings.CutPrefix(value, "@arg."); ok {
		idx, err := strconv.Atoi(idxStr)
		if err == nil && idx >= 1 {
			var positional []string
			for _, arg := range cliArgs {
				if !strings.HasPrefix(arg, "-") {
					positional = append(positional, arg)
				}
			}
			if idx <= len(positional) {
				return positional[idx-1]
			}
		}
		return ""
	}

	return value
}

func resolveConfigRefsInValue(cfg map[string]string, cliArgs []string, value *Value) {
	resolveConfigRefsInValueWithMode(cfg, cliArgs, value, false)
}

func resolveConfigRefsInValueWithMode(cfg map[string]string, cliArgs []string, value *Value, preserveCLI bool) {
	if value == nil {
		return
	}
	switch value.Kind {
	case ValueString:
		if preserveCLI && isPreservedCLIReference(value.Str) {
			return
		}
		// Raw configuration and CLI references remain text, including quoted references.
		if !value.preserveString {
			value.preserveString = strings.HasPrefix(value.Str, "@config.") ||
				strings.HasPrefix(value.Str, "@flag.") || strings.HasPrefix(value.Str, "@arg.")
		}
		value.Str = resolveConfigString(cfg, cliArgs, value.Str)
	case ValueRef:
		if strings.HasPrefix(value.Ref, "config.") ||
			strings.HasPrefix(value.Ref, "flag.") || strings.HasPrefix(value.Ref, "arg.") {
			if preserveCLI {
				return
			}
			value.preserveString = true
			value.Kind = ValueString
			value.Str = resolveConfigString(cfg, cliArgs, "@"+value.Ref)
			value.Ref = ""
		}
	case ValueMap:
		for _, spread := range value.Spreads {
			resolveConfigRefsInValueWithMode(cfg, cliArgs, spread, preserveCLI)
		}
		for i := range value.Map {
			resolveConfigRefsInValueWithMode(cfg, cliArgs, value.Map[i].Value, preserveCLI)
		}
	case ValueSlice:
		for _, item := range value.Slice {
			resolveConfigRefsInValueWithMode(cfg, cliArgs, item, preserveCLI)
		}
	case ValueNumber, ValueBool, ValueNull, ValueBare, ValueTyped, ValueExpression:
	}
}

func isPreservedCLIReference(value string) bool {
	return strings.HasPrefix(value, "@config.") ||
		strings.HasPrefix(value, "@flag.") ||
		strings.HasPrefix(value, "@arg.")
}

func buildPayload(ctx context.Context, in any, a *Atom) (map[string]any, error) {
	m, _ := in.(map[string]any)
	merged := make(map[string]any, len(m)+len(a.Params)+len(a.Args)+4)
	mergeActionInput(merged, in, false, a.preserveInputSecrets)
	for k, v := range a.Params {
		merged[k] = v
	}
	maps.Copy(merged, a.ParamValues)
	spreads, err := resolveArgumentSpreads(ctx, m, a)
	if err != nil {
		return nil, err
	}
	maps.Copy(merged, spreads)
	for k, v := range a.Args {
		resolved, err := resolveValue(ctx, v, in)
		if err != nil {
			return nil, err
		}
		merged[k] = resolved
	}
	if a.Prompt != "" {
		merged["prompt"] = a.Prompt
	}
	if len(a.Targets) > 0 {
		merged["targets"] = a.Targets
	}
	if len(a.Excludes) > 0 {
		merged["excludes"] = a.Excludes
	}
	return merged, nil
}

func buildExplicitArgumentsPayload(ctx context.Context, in any, a *Atom) (map[string]any, error) {
	state, _ := in.(map[string]any)
	out := make(map[string]any, len(a.Params)+len(a.ParamValues)+len(a.Args)+3)
	for key, value := range a.Params {
		out[key] = value
	}
	maps.Copy(out, a.ParamValues)
	spreads, err := resolveArgumentSpreads(ctx, state, a)
	if err != nil {
		return nil, err
	}
	maps.Copy(out, spreads)
	for key, value := range a.Args {
		resolved, err := resolveValue(ctx, value, in)
		if err != nil {
			return nil, err
		}
		out[key] = resolved
	}
	if a.Prompt != "" {
		out["prompt"] = a.Prompt
	}
	if len(a.Targets) > 0 {
		out["targets"] = a.Targets
	}
	if len(a.Excludes) > 0 {
		out["excludes"] = a.Excludes
	}
	return out, nil
}

func resolveArgumentSpreads(ctx context.Context, state map[string]any, a *Atom) (map[string]any, error) {
	if len(a.ArgSpreads) == 0 {
		return nil, nil //nolint:nilnil // Empty spreads are represented by a nil map for maps.Copy callers.
	}
	spreadValues := make(map[string]any)
	for _, spread := range a.ArgSpreads {
		resolved, err := resolveValue(ctx, spread, state)
		if err != nil {
			return nil, err
		}
		object, ok := objectMapValue(resolved)
		if !ok {
			return nil, xerr.Validation("argument-map spread must resolve to an object")
		}
		maps.Copy(spreadValues, object)
	}
	return spreadValues, nil
}

func objectMapValue(value any) (map[string]any, bool) {
	switch current := value.(type) {
	case map[string]any:
		return current, true
	case map[string]string:
		out := make(map[string]any, len(current))
		for key, item := range current {
			out[key] = item
		}
		return out, true
	default:
		return nil, false
	}
}

// Path references remain map-scoped; whole-value references and expressions receive the exact input.
func resolveValue(ctx context.Context, v *Value, state any) (any, error) {
	if v == nil {
		return nil, nil //nolint:nilnil // A missing Value preserves the existing null resolution.
	}
	switch v.Kind {
	case ValueString:
		return v.Str, nil
	case ValueTyped:
		return v.Typed, nil
	case ValueBare:
		if val, ok := lookupSymbolValue(ctx, v.Str); ok {
			return RuntimeSymbolValue(val), nil
		}
		return v.Str, nil
	case ValueNumber:
		return v.Num, nil
	case ValueBool:
		return v.Bool, nil
	case ValueNull:
		return nil, nil //nolint:nilnil // Null is a valid resolved argument value.
	case ValueRef:
		if v.Ref == "" {
			return state, nil
		}
		input, _ := state.(map[string]any)
		val, _ := maputil.LookupPath(input, v.Ref)
		return val, nil
	case ValueExpression:
		if v.Program == nil {
			return nil, xerr.Internal("argument-map expression was not compiled")
		}
		if err := rejectUnavailableExpressionBinding(ctx, v.Expression, state); err != nil {
			return nil, err
		}
		return v.Program.Evaluate(ctx, state)
	case ValueMap:
		return resolveMapValue(ctx, v, state)
	case ValueSlice:
		return resolveSliceValue(ctx, v, state)
	}
	return nil, xerr.Validation(fmt.Sprintf("unsupported argument value kind %d", v.Kind))
}

func resolveMapValue(ctx context.Context, v *Value, state any) (any, error) {
	out := make(map[string]any, len(v.Map)+len(v.Spreads))
	for _, spread := range v.Spreads {
		resolved, err := resolveValue(ctx, spread, state)
		if err != nil {
			return nil, err
		}
		object, ok := objectMapValue(resolved)
		if !ok {
			return nil, xerr.Validation("object spread must resolve to an object")
		}
		maps.Copy(out, object)
	}
	for _, e := range v.Map {
		resolved, err := resolveValue(ctx, e.Value, state)
		if err != nil {
			return nil, err
		}
		out[e.Key] = resolved
	}
	return out, nil
}

func resolveSliceValue(ctx context.Context, v *Value, state any) (any, error) {
	out := make([]any, len(v.Slice))
	for i, e := range v.Slice {
		resolved, err := resolveValue(ctx, e, state)
		if err != nil {
			return nil, err
		}
		out[i] = resolved
	}
	return out, nil
}

func rejectUnavailableExpressionBinding(ctx context.Context, source string, input any) error {
	names := ExpressionUnavailableBindingNames(ctx)
	if len(names) == 0 {
		return nil
	}
	env := MergeSymbolNamespaces(ctx, BuildEnv(input))
	failedBindings := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, available := env[name]; !available {
			failedBindings[name] = struct{}{}
		}
	}
	if len(failedBindings) == 0 {
		return nil
	}
	// This scan is best-effort: source-local compilers may accept syntax that
	// expr's AST parser cannot inspect.
	tree, err := parser.Parse(PreprocessDots(source))
	if err == nil {
		// The AST keeps string literals and map keys separate from identifiers.
		references := make(map[string]struct{})
		ast.Find(tree.Node, func(node ast.Node) bool {
			identifierNode, ok := node.(*ast.IdentifierNode)
			if !ok {
				return false
			}
			if _, failed := failedBindings[identifierNode.Value]; failed {
				references[identifierNode.Value] = struct{}{}
			}
			return false
		})
		for _, name := range names {
			if _, referenced := references[name]; referenced {
				return xerr.Validation(fmt.Sprintf("pipeline binding %q is unavailable because its action failed", name))
			}
		}
	}
	return nil
}

func resolveSymbolsInAtom(ctx context.Context, a *Atom) {
	resolveSymbolsInValue(ctx, a.DirectInput)
	for key, value := range a.Params {
		if val, ok := lookupSymbolValue(ctx, value); ok {
			if typed, ok := val.(TypedSymbolValue); ok {
				if a.ParamValues == nil {
					a.ParamValues = make(map[string]any)
				}
				a.ParamValues[key] = typed.Value
				continue
			}
			a.Params[key] = fmt.Sprint(val)
		}
	}
	for _, value := range a.Args {
		resolveSymbolsInValue(ctx, value)
	}
	for _, value := range a.ArgSpreads {
		resolveSymbolsInValue(ctx, value)
	}
	a.ModifierValues = resolveTypedModifierValues(ctx, a.Modifiers, a.ModifierValues)
}

func resolveTypedModifierValues(ctx context.Context, raws []string, values []ModifierValue) []ModifierValue {
	out := make([]ModifierValue, len(raws))
	copy(out, values)
	for i, raw := range raws {
		if i >= len(values) {
			out[i] = ModifierValue{Raw: raw}
		} else {
			out[i].Raw = raw
		}
		input := &out[i]
		if input.Typed || input.Quoted || !strings.Contains(raw, "=") {
			continue
		}
		name, symbol := splitRawModifier(raw)
		if value, ok := lookupSymbolValue(ctx, symbol); ok {
			if typed, ok := value.(TypedSymbolValue); ok {
				input.Value = typed.Value
				input.Typed = true
				input.Raw = name + "=" + symbol
			}
		}
	}
	return out
}

func resolveSymbolsInValue(ctx context.Context, value *Value) {
	if value == nil {
		return
	}
	switch value.Kind {
	case ValueBare:
		if val, ok := lookupSymbolValue(ctx, value.Str); ok {
			if typed, ok := val.(TypedSymbolValue); ok {
				switch native := typed.Value.(type) {
				case string:
					value.Kind = ValueString
					value.Str = native
				default:
					value.Kind = ValueTyped
					value.Typed = native
				}
				return
			}
			switch v := val.(type) {
			case string:
				value.Kind = ValueString
				value.Str = v
			case float64:
				value.Kind = ValueNumber
				value.Num = v
			case int:
				value.Kind = ValueNumber
				value.Num = float64(v)
			case int64:
				value.Kind = ValueNumber
				value.Num = float64(v)
			case bool:
				value.Kind = ValueBool
				value.Bool = v
			case xfile.Ref:
				value.Kind = ValueTyped
				value.Typed = v
			default:
				value.Kind = ValueTyped
				value.Typed = val
			}
		}
	case ValueMap:
		for i := range value.Spreads {
			resolveSymbolsInValue(ctx, value.Spreads[i])
		}
		for i := range value.Map {
			resolveSymbolsInValue(ctx, value.Map[i].Value)
		}
	case ValueSlice:
		for _, item := range value.Slice {
			resolveSymbolsInValue(ctx, item)
		}
	case ValueString, ValueNumber, ValueBool, ValueNull, ValueRef, ValueTyped, ValueExpression:
	}
}

func lookupSymbolValue(ctx context.Context, raw string) (any, bool) {
	ns, name, ok := strings.Cut(raw, ".")
	if !ok {
		return nil, false
	}
	if ctx != nil {
		if local := LocalSymbolsFrom(ctx); local != nil {
			if localNS, exists := local[ns]; exists {
				return maputil.LookupPath(localNS.Symbols, name)
			}
		}
		if bundles := bundleSymbolsFromContext(ctx); bundles != nil {
			if bundleNS, exists := bundles[ns]; exists {
				return maputil.LookupPath(bundleNS.Symbols, name)
			}
		}
	}
	return LookupSymbol(ns, name)
}

func BuildEnv(input any) map[string]any {
	if m, ok := input.(map[string]any); ok {
		env := make(map[string]any, len(m)+1)
		maps.Copy(env, m)
		env[ExpressionRootName] = m
		return env
	}
	return map[string]any{ExpressionRootName: input, "result": input}
}

// BuildExpressionEnv extends BuildEnv by exposing exported struct fields and
// their expr/json/snake_case aliases as top-level names. Map inputs already
// expose their keys directly. This lets bare identifiers in conditions read
// typed action outputs without changing member-path semantics.
func BuildExpressionEnv(input any) map[string]any {
	env := BuildEnv(input)
	if _, ok := input.(map[string]any); ok {
		return env
	}
	value := reflect.ValueOf(input)
	for value.IsValid() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) {
		if value.IsNil() {
			return env
		}
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return env
	}
	add := func(alias string, fieldValue reflect.Value) {
		if alias == "" || alias == ExpressionInputName || alias == ExpressionRootName || alias == ExpressionStateName {
			return
		}
		if _, builtin := ExpressionBuiltinCollision(alias); builtin {
			return
		}
		if _, exists := env[alias]; exists {
			return
		}
		env[alias] = fieldValue.Interface()
	}
	fields := ExpressionStructFields(value.Type())
	for _, aliases := range []func(ExpressionField) []string{
		ExpressionField.PrimaryAliases,
		ExpressionField.SnakeAliases,
	} {
		for index := range fields {
			fieldValue, ok := ExpressionFieldValue(value, fields[index].Index)
			if !ok || !fieldValue.CanInterface() {
				continue
			}
			for _, alias := range aliases(fields[index]) {
				add(alias, fieldValue)
			}
		}
	}
	return env
}

func PreprocessDots(src string) string {
	return PreprocessDotsWithRoots(src, nil)
}

// PreprocessDotsWithRoots additionally qualifies current-payload paths whose
// first field collides with one of the named roots in extraRoots.
func PreprocessDotsWithRoots(src string, extraRoots map[string]struct{}) string {
	return preprocessDots(src, extraRoots, false)
}

// PreprocessDotsForCurrentPayload qualifies every leading payload-dot path
// with __root__, preserving the distinction from lexical expression roots.
func PreprocessDotsForCurrentPayload(src string) string {
	return preprocessDots(src, nil, true)
}

func preprocessDots(src string, extraRoots map[string]struct{}, forceCurrentPayload bool) string {
	var out strings.Builder
	out.Grow(len(src))

	var quote byte
	for i, n := 0, len(src); i < n; {
		c := src[i]
		if quote != 0 {
			quote, i = writePreprocessedQuotedByte(src, i, quote, &out)
			continue
		}

		switch c {
		case '"', '\'', '`':
			quote = c
			out.WriteByte(c)
			i++
		case '.':
			i = writePreprocessedDot(src, i, extraRoots, forceCurrentPayload, &out)
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

func writePreprocessedQuotedByte(src string, index int, quote byte, out *strings.Builder) (nextQuote byte, nextIndex int) {
	c := src[index]
	out.WriteByte(c)
	if c == '\\' && quote != '`' && index+1 < len(src) {
		out.WriteByte(src[index+1])
		return quote, index + 2
	}
	if c == quote {
		quote = 0
	}
	return quote, index + 1
}

func writePreprocessedDot(src string, index int, extraRoots map[string]struct{}, forceCurrentPayload bool, out *strings.Builder) int {
	if index+1 < len(src) && src[index+1] == '.' && (index+2 == len(src) || src[index+2] != '.') {
		out.WriteString("..")
		return index + 2
	}
	if index > 0 && (isDotMemberAccess(src[index-1]) || src[index-1] == '?') {
		out.WriteByte('.')
		return index + 1
	}
	if index+1 < len(src) && identifier.IsStartByte(src[index+1]) {
		end := index + 2
		for end < len(src) && identifier.IsContinueByte(src[end]) {
			end++
		}
		// Use the installed expr version's registry, not a drifting hand-written list.
		// Ordinary fields retain the established .name -> name rewrite.
		if forceCurrentPayload || dotFieldNeedsRoot(src[index+1:end], extraRoots) {
			out.WriteString(ExpressionRootName + ".")
		}
		return index + 1
	}
	out.WriteString(ExpressionRootName)
	return index + 1
}

func dotFieldNeedsRoot(name string, extraRoots map[string]struct{}) bool {
	if _, isExtraRoot := extraRoots[name]; isExtraRoot {
		return true
	}
	if _, collides := builtin.Index[name]; collides {
		return true
	}
	// expr's literal/operator keywords cannot safely become bare identifiers.
	// __root__ is Flow's own environment binding, not the user's field.
	switch name {
	case "true", literalFalse, "nil", "null", "not", "in", "or", "and", "matches", "contains",
		"startsWith", "endsWith", "let", "if", "else", ExpressionInputName, ExpressionRootName:
		return true
	}
	return false
}

func isDotMemberAccess(prev byte) bool {
	switch {
	case prev >= 'a' && prev <= 'z',
		prev >= 'A' && prev <= 'Z',
		prev >= '0' && prev <= '9':
		return true
	case prev == '_', prev == ')', prev == ']', prev == '#', prev == '@':
		return true
	}
	return false
}

func injectConfigIntoParams(params map[string]any, target any, cfg map[string]string) (map[string]any, error) {
	if len(cfg) == 0 || target == nil {
		return params, nil
	}
	typ, ok := target.(reflect.Type)
	if !ok {
		typ = reflect.TypeOf(target)
	}
	if typ == nil {
		return params, nil
	}
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return params, nil
	}
	if params == nil {
		params = make(map[string]any, typ.NumField())
	}
	for field := range typ.Fields() {
		if !field.IsExported() {
			continue
		}
		jsonName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if jsonName == "-" {
			continue
		}
		if jsonName == "" {
			jsonName = field.Name
		}
		if _, exists := params[jsonName]; exists {
			continue
		}
		raw, ok := cfg[jsonName]
		if !ok {
			continue
		}
		value, err := action.CoerceStringValue(raw, field.Type)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", jsonName, err)
		}
		params[jsonName] = value
	}
	return params, nil
}

func (d *DecoratedExpr) Analyze(r CapabilityResolver) error {
	return d.Inner.Analyze(r)
}

func (d *DecoratedExpr) Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	inner, err := d.Inner.Build(ctx, bCtx)
	if err != nil {
		return nil, err
	}
	if bCtx.Modifiers == nil || len(d.Modifiers) == 0 {
		return inner, nil
	}
	cfg, cliArgs := compileConfigFromCtx(ctx)
	modifiers := resolveConfigRefsInModifiers(cfg, cliArgs, d.Modifiers)
	values := resolveTypedModifierValues(ctx, modifiers, d.ModifierValues)
	modified, err := bCtx.Modifiers.ApplyAllValues(inner, values)
	if err != nil {
		if hasTypedModifierValues(values) {
			return nil, SourceError(d.Pos, "%w", err)
		}
		return nil, err
	}
	return inspectBuiltChild(bCtx, modified, "modifier", action.IntrospectionChild{
		Node: inner, Relation: IntrospectionKindWraps, Role: IntrospectionKindAction,
	}), nil
}

func runAtomAdvisers(a *Atom, act action.AnyAction, bCtx *BuildContext, advisers []AtomAdviseFunc) (action.AnyAction, error) {
	if len(advisers) == 0 {
		return act, nil
	}
	original := act
	builder := action.Dynamic(act)
	modifiersBefore := slices.Clone(a.Modifiers)
	var ranAdvisor bool
	for _, advise := range advisers {
		if advise == nil {
			continue
		}
		ranAdvisor = true
		if err := advise(a, builder); err != nil {
			return nil, xerr.Validation("atom "+a.Name+" advisor: "+err.Error(), err)
		}
	}
	if !ranAdvisor {
		return act, nil
	}
	// Advisers may mutate the AST and/or add Kernel builder middleware. Always
	// materialize the builder when an adviser runs; otherwise middleware-only
	// policies are silently discarded. Preserve the existing introspection
	// shape unless an adviser actually consumed or changed source modifiers.
	act = builder.Build()
	if composition, ok := original.(action.IntrospectionProvider); ok {
		act = action.WithComposition(act, composition.Introspection())
	}
	if !slices.Equal(modifiersBefore, a.Modifiers) {
		act = inspectBuiltChild(bCtx, act, "advisor", action.IntrospectionChild{
			Node: original, Relation: "wraps", Role: IntrospectionKindAction,
		})
	}
	return act, nil
}

func finalizeAtomAction(a *Atom, bCtx *BuildContext, act action.AnyAction, isolateInput bool) (action.AnyAction, error) {
	if bCtx != nil && bCtx.Resolver != nil {
		if contract, ok := contractForExpr(bCtx.Resolver, a); ok {
			a.SecretBoundary = a.SecretBoundary || contract.SecretBoundary
			if secret.TypeContains(contract.Input.Type) {
				a.SecretRequestType = contract.Input.Type
			}
			if secret.TypeContains(contract.Output.Type) {
				a.SecretResponseType = contract.Output.Type
			}
			if contract.SecretBoundary {
				a.SecretInputNormalizer = contract.SecretInputNormalizer
			}
		}
	}
	injected := hasInjections(a) || a.NamedPipelineArgs
	if injected {
		inner := act
		if a.DirectInput != nil {
			act = inspectBuiltChild(bCtx, wrapWithDirectInput(inner, a), "direct_input", action.IntrospectionChild{
				Node: inner, Relation: IntrospectionKindWraps, Role: IntrospectionKindAction,
			})
		} else {
			wrap := wrapWithInjections
			if a.NamedPipelineArgs {
				wrap = wrapWithNamedPipelineArgs
			} else if isolateInput {
				wrap = wrapWithExplicitArgumentPayload
			}
			act = inspectBuiltChild(bCtx, wrap(inner, a), "injection", action.IntrospectionChild{
				Node: inner, Relation: IntrospectionKindWraps, Role: IntrospectionKindAction,
			})
		}
	}
	if bCtx.Modifiers == nil || len(a.Modifiers) == 0 {
		if !injected {
			act = inspectBuiltAction(bCtx, act)
		}
		return positionAtomAction(a, act), nil
	}
	modified, err := bCtx.Modifiers.ApplyAllValues(act, a.ModifierValues)
	if err != nil {
		if hasTypedModifierValues(a.ModifierValues) {
			return nil, SourceError(a.Pos, "%w", err)
		}
		return nil, err
	}
	modified = inspectBuiltChild(bCtx, modified, "modifier", action.IntrospectionChild{
		Node: act, Relation: "wraps", Role: IntrospectionKindAction,
	})
	return positionAtomAction(a, modified), nil
}

func positionAtomAction(a *Atom, act action.AnyAction) action.AnyAction {
	if a.Pos.File == "" {
		return act
	}
	positioned := wrapWithSourcePosition(act, a)
	if composition, ok := act.(action.IntrospectionProvider); ok {
		return action.WithComposition(positioned, composition.Introspection())
	}
	return positioned
}

func hasTypedModifierValues(values []ModifierValue) bool {
	for _, value := range values {
		if value.Typed {
			return true
		}
	}
	return false
}
