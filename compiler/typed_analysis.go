package compiler

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/secret"
)

// TypeAnalysisContext carries the type information available at a point in a
// pipeline. Input is the current payload; Bindings contains outputs previously
// named with `as` in the same pipeline scope.
type TypeAnalysisContext struct {
	Resolver CapabilityResolver
	Input    TypeDescriptor
	// OriginalInput is the payload supplied when the expression scope began.
	// A nil pointer preserves standalone-analysis behavior by treating Input as
	// the original request; a non-nil descriptor may intentionally have no type.
	OriginalInput    *TypeDescriptor
	Bindings         map[string]TypeDescriptor
	PipelineBindings map[string]struct{}
	// PipelineInputBindings identifies named inputs declared by a pipeline
	// signature; unlike `as` outputs, these names select the typed request root.
	PipelineInputBindings map[string]struct{}
	SymbolNamespaces      map[string]SymbolNamespace
	ArgSchemas            map[string][]ArgFieldSpec
	CheckExpression       TypedSourceExpressionChecker
	ExpressionCompiler    ExpressionCompiler
	// StrictTypes rejects unproven static types at typed boundaries. It is
	// distinct from runtime request-validation strictness.
	StrictTypes     bool
	Warn            func(CompileWarning)
	projectionInput bool
	// PossiblyDroppedFields records fields that an earlier payload-replacing
	// action may have discarded. Projection analysis uses it for warnings only.
	PossiblyDroppedFields map[string]DroppedFieldInfo
	// StateReplacedWarned deduplicates replacement warnings across one pipeline.
	StateReplacedWarned map[string]struct{}
}

// DroppedFieldInfo identifies the action that may have replaced a previously
// available payload field.
type DroppedFieldInfo struct {
	Action   string
	Position Position
}

// TypedExpressionAnalyzer is an optional static-analysis contract for AST
// extensions that need the type of the current pipeline value or its `as`
// bindings. An analyzer is responsible for analyzing any child expressions
// whose context it owns. Unknown types are represented by a nil Type.
type TypedExpressionAnalyzer interface {
	AnalyzeTypes(TypeAnalysisContext) (TypeDescriptor, error)
}

// TypedExpressionBinding is implemented by pass-through expressions that
// introduce a lexical binding for subsequent pipeline steps, such as `let`.
// The returned output remains the current pipeline value; binding is added to
// the pipeline's local binding maps by analyzeTypedPipeWithBindings.
type TypedExpressionBinding interface {
	AnalyzeTypesWithBinding(TypeAnalysisContext) (output TypeDescriptor, name string, binding TypeDescriptor, err error)
}

// TypedProjectionOutput marks expressions whose inferred output is a Flow
// projection and therefore uses projection-specific edge compatibility.
type TypedProjectionOutput interface {
	Expr
	ProjectionOutput()
}

// TypedExpressionCheck lets a core AST node delegate type-aware validation to
// the extension that parsed it, without making the compiler depend on that
// extension's expression language.
type TypedExpressionCheck func(TypeAnalysisContext) (TypeDescriptor, error)

// TypedSourceExpressionChecker compiles a source-language expression against
// the static input and binding types available at that point in the AST.
type TypedSourceExpressionChecker func(string, TypeAnalysisContext, Position) (TypeDescriptor, error)

// analyzeTypedRoot propagates declared action output types through linear
// pipelines and returns the root's inferred descriptor for boundary checks.
func analyzeTypedRoot(ctx TypeAnalysisContext, root Expr) (TypeDescriptor, error) {
	ctx = withPipelineBindingNames(ctx)
	return analyzeTypedNode(ctx, root)
}

// AnalyzeTypedExpression analyzes one AST node with the supplied static
// context. Composite extension nodes use this to analyze their children while
// preserving or intentionally narrowing the child's input context.
func AnalyzeTypedExpression(ctx TypeAnalysisContext, expr Expr) (TypeDescriptor, error) {
	if ctx.Resolver == nil {
		return TypeDescriptor{}, xerr.Internal("typed analysis: capability resolver is nil")
	}
	ctx = withPipelineBindingNames(ctx)
	ctx.Bindings = cloneTypeBindings(ctx.Bindings)
	return analyzeTypedNode(ctx, expr)
}

// AnalyzeTypedExpressionWithBindings analyzes one AST node and returns the
// lexical bindings visible at its end. Composite expressions use this when
// validating a handler that runs after the analyzed expression completes.
func AnalyzeTypedExpressionWithBindings(
	ctx TypeAnalysisContext,
	expr Expr,
) (TypeDescriptor, map[string]TypeDescriptor, error) {
	if ctx.Resolver == nil {
		return TypeDescriptor{}, nil, xerr.Internal("typed analysis: capability resolver is nil")
	}
	ctx = withPipelineBindingNames(ctx)
	ctx.Bindings = cloneTypeBindings(ctx.Bindings)
	return analyzeTypedExpressionWithBindings(ctx, expr)
}

func analyzeTypedExpressionWithBindings(
	ctx TypeAnalysisContext,
	expr Expr,
) (TypeDescriptor, map[string]TypeDescriptor, error) {
	switch current := expr.(type) {
	case *PipeExpr:
		return analyzeTypedPipeWithBindings(ctx, current)
	case *BindingExpr:
		if err := validateTypedPipelineInputRebinding(ctx, current.Name, current.Pos); err != nil {
			return TypeDescriptor{}, nil, err
		}
		warnOnBindingShadowing(ctx, current.Name, current.Pos)
		if mergeName, mergePos, hasMerge := nodeAsMergeName(current.Inner); hasMerge {
			if err := validateAsMergeName(mergeName, mergePos); err != nil {
				return TypeDescriptor{}, nil, err
			}
			return TypeDescriptor{}, nil, SourceError(mergePos, "step uses both :as=%s and postfix `as %s`; one result, one name — drop one", mergeName, current.Name)
		}
		output, bindings, err := analyzeTypedExpressionWithBindings(ctx, current.Inner)
		if err != nil {
			return TypeDescriptor{}, nil, err
		}
		slimmed, err := applyBindingSelection(current, output)
		if err != nil {
			return TypeDescriptor{}, nil, err
		}
		bindings[current.Name] = slimmed
		return slimmed, bindings, nil
	case *DecoratedExpr:
		return analyzeTypedExpressionWithBindings(ctx, current.Inner)
	default:
		output, err := analyzeTypedNode(ctx, expr)
		return output, ctx.Bindings, err
	}
}

func analyzeTypedNode(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, error) {
	output, err := analyzeTypedNodeUncached(ctx, node)
	return ensureStrictObjectContract(ctx, output), err
}

func ensureStrictObjectContract(ctx TypeAnalysisContext, output TypeDescriptor) TypeDescriptor {
	if ctx.StrictTypes && output.Object == nil && output.Type != nil && !output.Diverges {
		output.Object = objectContractFromType(output.Type, false)
	}
	return output
}

func analyzeTypedNodeUncached(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, error) {
	if node == nil {
		return TypeDescriptor{}, nil
	}
	// :as=name payload merge (F1a) on a standalone atom step: a
	// single-atom pipeline body never enters the pipe loop, so the
	// name/map-payload checks and the merged output shape are applied
	// here for every atom. Pipe-loop steps reach this same wrapper via
	// analyzeTypedNode with the loop's per-step context, so the loop
	// itself only owns the pipeline-scoped checks (never-both,
	// duplicate names).
	mergeName, mergePos, hasMerge := nodeAsMergeName(node)
	if hasMerge {
		if err := validateAsMergeName(mergeName, mergePos); err != nil {
			return TypeDescriptor{}, err
		}
		if decorated, ok := node.(*DecoratedExpr); ok && decorated != nil {
			if _, isParallel := decorated.Inner.(ParallelBranchNode); isParallel {
				return TypeDescriptor{}, SourceError(mergePos, ":as=%s is not supported on parallel blocks yet; bind the result with postfix `as %s` or merge it in a following step", mergeName, mergeName)
			}
		}
		if !descriptorIsMapPayload(ctx.Input, ctx.projectionInput) {
			return TypeDescriptor{}, SourceError(mergePos, ":as=%s needs a map payload; use `as %s` instead for a typed result (step %s)", mergeName, mergeName, atomDisplayName(node))
		}
	}
	output, err := analyzeTypedNodeUncachedInner(ctx, node)
	if err != nil {
		return output, err
	}
	switch {
	case hasMerge:
		return mergedAsDescriptor(ctx.Input, mergeName, output), nil
	default:
		return output, nil
	}
}

func analyzeTypedNodeUncachedInner(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, error) {
	if output, handled, err := analyzeTypedPipelineNode(ctx, node); handled || err != nil {
		return output, err
	}
	if analyzer, ok := node.(TypedExpressionAnalyzer); ok {
		ctx.Bindings = cloneTypeBindings(ctx.Bindings)
		return analyzer.AnalyzeTypes(ctx)
	}
	if contract, ok := contractForExpr(ctx.Resolver, node); ok {
		return analyzeTypedContractCall(ctx, node, contract)
	}
	return analyzeTypedExpressionNode(ctx, node)
}

//nolint:gocyclo // Explicit branches preserve the secret, schema and argument boundary checks.
func analyzeTypedContractCall(ctx TypeAnalysisContext, node Expr, contract CapabilityContract) (TypeDescriptor, error) {
	atom, isAtom := node.(*Atom)
	if err := validateStrictPipelineBoundary(ctx, atom, contract); err != nil {
		return TypeDescriptor{}, err
	}
	secretContract := contract.SecretBoundary || secret.TypeContains(contract.Input.Type)
	if isAtom && atom != nil {
		atom.SecretBoundary = atom.SecretBoundary || secretContract
		if secret.TypeContains(contract.Input.Type) {
			atom.SecretRequestType = contract.Input.Type
		}
		if secret.TypeContains(contract.Output.Type) {
			atom.SecretResponseType = contract.Output.Type
		}
		if contract.SecretBoundary {
			atom.SecretInputNormalizer = contract.SecretInputNormalizer
		}
	}
	input := ctx.Input
	var err error
	hasExplicit := isAtom && atom != nil && hasExplicitArguments(atom)
	isolatedCall := hasExplicit && contract.IsolatedInput
	namedPipelineArgs := isAtom && atom != nil &&
		(atom.NamedPipelineArgs || (isolatedCall && len(atom.ArgSpreads) == 0) || secretContract && atom.HasArgumentObject)
	switch {
	case secretContract && namedPipelineArgs:
		input, err = analyzeTypedNamedPayload(ctx, atom)
	case isolatedCall && len(atom.ArgSpreads) > 0:
		// Spread keys are runtime data; keep type checking conservative here.
		input = TypeDescriptor{}
	case isolatedCall:
		input, err = analyzeTypedNamedPayload(ctx, atom)
	case secretContract && isAtom && atom != nil && atom.DirectInput != nil:
		input, err = analyzeTypedValue(ctx, atom.Pos, atom.DirectInput)
	default:
		if isAtom && atom != nil && hasInjections(atom) && descriptorContainsSecret(input) {
			if input.ContainsSecret && !secret.TypeContains(input.Type) {
				err = secretBoundaryError(atom.Pos, contract.Name)
			} else {
				input.Type = secret.WithoutSecrets(input.Type)
				input.ContainsSecret = false
			}
		} else if descriptorContainsSecret(input) && !secretContract {
			position := Position{}
			if isAtom && atom != nil {
				position = atom.Pos
			}
			err = secretBoundaryError(position, contract.Name)
		}
	}
	if err == nil && isolatedCall {
		err = validateNamedArgumentContract(ctx, atom, contract)
	}
	if err == nil && hasExplicit && !isolatedCall && !secretContract && contract.Input.Object != nil && len(ctx.ArgSchemas[atom.Name]) == 0 {
		// Ordinary actions merge arguments over the current input. Missing
		// fields may still arrive from that input, but an explicitly
		// supplied wrong-typed field is always an error.
		err = validateExplicitArgumentTypes(ctx, atom, contract)
	}
	runtimeSecretInput := contract.SecretInputNormalizer && input.RuntimeInput && input.Type == nil &&
		!descriptorContainsSecret(input) && secret.TypeContains(contract.Input.Type)
	// Object-form pipeline calls `{ ... } -> pipeline.foo` remain
	// runtime-validated for compatibility in PR1; named-argument calls use
	// the full schema object contract above. Secret boundaries stay strict.
	skipSchemaBoundaryCheck := isAtom && !secretContract && contract.SchemaBoundary && !hasExplicit && !ctx.StrictTypes
	namedArgsValidated := isolatedCall && contract.Input.Object != nil && !contract.Input.Object.Array && len(atom.ArgSpreads) == 0
	if err == nil && !runtimeSecretInput && !skipSchemaBoundaryCheck && !namedArgsValidated {
		if ctx.StrictTypes {
			err = requireStrictKnownValue(input, contract.Input, "pipeline value", contract.Name)
		}
		if err == nil && ctx.StrictTypes && isAtom && !hasExplicit && !secretContract &&
			contract.Input.Object != nil {
			err = validateStrictObjectDescriptor(input, contract.Input.Object, contract.Name)
		}
		if err == nil && ctx.projectionInput {
			err = requireProjectionShapeCompatible(input, contract.Input, contract.Name)
		} else if err == nil {
			err = requireCompatible(input, contract.Input, "pipeline value", contract.Name)
		}
	}
	if err == nil && !runtimeSecretInput && secretContract && secret.TypeContains(contract.Input.Type) &&
		!secret.FitsType(input.Type, contract.Input.Type) {
		position := Position{}
		if isAtom && atom != nil && !namedPipelineArgs {
			position = atom.Pos
		}
		return TypeDescriptor{}, secretBoundaryError(position, contract.Name)
	}
	if err != nil {
		if isAtom && atom != nil && atom.Pos.File != "" {
			if _, positioned := PositionOf(err); !positioned {
				return TypeDescriptor{}, SourceError(atom.Pos, "%w", err)
			}
		}
		return TypeDescriptor{}, err
	}
	if isAtom && atom != nil {
		if err := analyzeTypedAtomValues(ctx, atom); err != nil {
			return TypeDescriptor{}, err
		}
	}
	if isAtom && !hasExplicit && atom.DirectInput == nil && isIdentityAction(ctx.Resolver, node) {
		return ctx.Input, nil
	}
	return contract.Output, nil
}

func isIdentityAction(resolver CapabilityResolver, node Expr) bool {
	atom, ok := node.(*Atom)
	if !ok || resolver == nil {
		return false
	}
	act, ok := resolver.Action(atom.Name)
	if !ok {
		return false
	}
	meta := act.Describe()
	if meta == nil {
		return false
	}
	// Identity-tagged actions preserve their input's static type.
	return slices.Contains(meta.Tags, "identity")
}

func analyzeTypedPipelineNode(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, bool, error) {
	switch current := node.(type) {
	case *PipeExpr:
		return analyzeTypedPipe(ctx, current)
	case *BindingExpr:
		if err := validateTypedPipelineInputRebinding(ctx, current.Name, current.Pos); err != nil {
			return TypeDescriptor{}, true, err
		}
		warnOnBindingShadowing(ctx, current.Name, current.Pos)
		if mergeName, mergePos, hasMerge := nodeAsMergeName(current.Inner); hasMerge {
			if err := validateAsMergeName(mergeName, mergePos); err != nil {
				return TypeDescriptor{}, true, err
			}
			return TypeDescriptor{}, true, SourceError(mergePos, "step uses both :as=%s and postfix `as %s`; one result, one name — drop one", mergeName, current.Name)
		}
		output, err := analyzeTypedNode(ctx, current.Inner)
		if err != nil {
			return TypeDescriptor{}, true, err
		}
		slimmed, err := applyBindingSelection(current, output)
		if err != nil {
			return TypeDescriptor{}, true, err
		}
		// The caller owns a cloned binding map for this analysis scope.
		ctx.Bindings[current.Name] = slimmed
		return slimmed, true, nil
	case *DecoratedExpr:
		output, err := analyzeTypedNode(ctx, current.Inner)
		return output, true, err
	default:
		return TypeDescriptor{}, false, nil
	}
}

func analyzeTypedPipe(ctx TypeAnalysisContext, pipe *PipeExpr) (TypeDescriptor, bool, error) {
	output, _, err := analyzeTypedPipeWithBindings(ctx, pipe)
	return output, true, err
}

func analyzeTypedPipeWithBindings(
	ctx TypeAnalysisContext,
	pipe *PipeExpr,
) (TypeDescriptor, map[string]TypeDescriptor, error) {
	state := ctx.Input
	localBindings := cloneTypeBindings(ctx.Bindings)
	localBindingNames := clonePipelineBindingNames(ctx.PipelineBindings)
	droppedFields := maps.Clone(ctx.PossiblyDroppedFields)
	stateReplacedWarned := maps.Clone(ctx.StateReplacedWarned)
	if stateReplacedWarned == nil {
		stateReplacedWarned = make(map[string]struct{})
	}
	projectionInput := false
	asMergeNames := make(map[string]struct{})
	for _, step := range flattenPipe(pipe) {
		inner, binding := unwrapBinding(step)
		if binding != nil {
			if err := validateTypedPipelineInputRebinding(ctx, binding.Name, binding.Pos); err != nil {
				return TypeDescriptor{}, nil, err
			}
			warnOnBindingShadowing(ctx, binding.Name, binding.Pos)
		}
		// :as=name payload merge (F1a): this loop owns only the
		// pipeline-scoped rules (never-both, duplicate names); name
		// validity, the map-payload rule and the merged output shape
		// are enforced centrally in analyzeTypedNodeUncached.
		if err := validatePipeStepAsMerge(inner, binding, asMergeNames); err != nil {
			return TypeDescriptor{}, nil, err
		}
		stepContext := ctx
		stepContext.Input = state
		stepContext.projectionInput = projectionInput
		stepContext.Bindings = localBindings
		stepContext.PipelineBindings = localBindingNames
		stepContext.PossiblyDroppedFields = droppedFields
		stepContext.StateReplacedWarned = stateReplacedWarned
		var output TypeDescriptor
		var bindingName string
		var bindingType TypeDescriptor
		var err error
		if letExpression, ok := inner.(TypedExpressionBinding); ok {
			output, bindingName, bindingType, err = letExpression.AnalyzeTypesWithBinding(stepContext)
		} else {
			output, err = analyzeTypedNode(stepContext, inner)
		}
		if err != nil {
			return TypeDescriptor{}, nil, err
		}
		if binding != nil {
			slimmed, selErr := applyBindingSelection(binding, output)
			if selErr != nil {
				return TypeDescriptor{}, nil, selErr
			}
			output = slimmed
			localBindings[binding.Name] = slimmed
			localBindingNames[binding.Name] = struct{}{}
		}
		if bindingName != "" {
			localBindings[bindingName] = bindingType
			localBindingNames[bindingName] = struct{}{}
		}
		if name, position, replaces := stateReplacingAction(ctx.Resolver, inner); replaces && descriptorIsDynamic(output) {
			previousFields := descriptorFieldNames(state)
			if len(previousFields) > 0 {
				if droppedFields == nil {
					droppedFields = make(map[string]DroppedFieldInfo)
				}
				for _, field := range previousFields {
					if _, exists := droppedFields[field]; !exists {
						droppedFields[field] = DroppedFieldInfo{Action: name, Position: position}
					}
				}
			}
		}
		for _, field := range descriptorFieldNames(output) {
			delete(droppedFields, field)
		}
		state = output
		projectionInput = isProjectionOutput(inner)
	}
	return state, localBindings, nil
}

func descriptorIsDynamic(descriptor TypeDescriptor) bool {
	if descriptor.Type == nil {
		return true
	}
	kind := descriptor.Type.Kind()
	return kind == reflect.Interface || kind == reflect.Map
}

// atomAsMergeName reports the :as=name payload-merge modifier on an
// atom step, if present. Modifiers arrive as "name=value" strings (see
// Parser.parseModifier); a bare ":as" yields an empty name here and is
// rejected by validateAsMergeName. Non-atom steps have no modifiers.
// nodeAsMergeName is the single entry point: decorated steps (projections,
// parallel blocks) route to decoratedAsMergeName, everything else to
// atomAsMergeName. Every :as= check — pipeline-scoped and per-node — goes
// through it so no step shape can bypass duplicate/never-both validation.
func nodeAsMergeName(node Expr) (name string, pos Position, found bool) {
	if decorated, ok := node.(*DecoratedExpr); ok && decorated != nil {
		return decoratedAsMergeName(decorated)
	}
	return atomAsMergeName(node)
}

func atomAsMergeName(node Expr) (name string, pos Position, found bool) {
	atom, ok := node.(*Atom)
	if !ok || atom == nil {
		return "", Position{}, false
	}
	for _, raw := range atom.Modifiers {
		modifierName, value, hasValue := strings.Cut(raw, "=")
		if modifierName != "as" {
			continue
		}
		if !hasValue {
			return "", atom.Pos, true
		}
		return value, atom.Pos, true
	}
	return "", Position{}, false
}

// mergedAsDescriptor builds the payload descriptor after a :as=name
// step: a clone of the input's object contract plus the merged name
// carrying the step output's type. Only called after
// descriptorIsMapPayload accepted the input, so the input is never a
// known struct: contract-only inputs clone their contract, struct-Type
// inputs (literal/projection shapes) contribute their JSON fields.
// Type stays nil so strict validation compares contracts, not Types
// (see applyBindingSelection). With no known input fields the result
// is dynamic apart from the merged name, and downstream field reads
// defer to runtime — the merge itself is guaranteed at runtime by
// flowruntime.NewAsMerge's map guard.
func mergedAsDescriptor(input TypeDescriptor, mergeName string, output TypeDescriptor) TypeDescriptor {
	fields, ordered, known := mergedAsInputFields(input)
	if !known {
		return TypeDescriptor{
			ContainsSecret:  input.ContainsSecret || output.ContainsSecret,
			RuntimeInput:    input.RuntimeInput,
			ExplicitDynamic: input.ExplicitDynamic,
		}
	}
	merged := cloneObjectContractFields(input.Object, fields, ordered)
	if _, exists := merged.Fields[mergeName]; !exists {
		merged.OrderedFields = append(merged.OrderedFields, mergeName)
	}
	fieldType := output.Type
	// Contract-only producers (a prior :as= step or a projection) carry
	// their shape in Object, not Type; preserve it as the merged
	// field's nested contract so downstream `.name.field` reads stay
	// statically checked.
	var nested *ObjectContract
	if fieldType == nil && output.Object != nil {
		nested = output.Object
	}
	merged.Fields[mergeName] = FieldContract{
		Name:            mergeName,
		Type:            fieldType,
		TypeLabel:       descriptorTypeLabel(output),
		Required:        true,
		Nested:          nested,
		ExplicitDynamic: output.ExplicitDynamic,
	}
	// The merged contract describes the input payload plus the merged
	// field; it no longer matches the input schema exactly, so drop
	// the schema name instead of misnaming it in downstream diagnostics.
	merged.SchemaName = ""
	return TypeDescriptor{
		ContainsSecret:  input.ContainsSecret || output.ContainsSecret,
		RuntimeInput:    input.RuntimeInput,
		ExplicitDynamic: input.ExplicitDynamic,
		Object:          merged,
	}
}

// mergedAsInputFields returns the input payload's known fields: its
// object contract when present, else the JSON fields of a struct Type
// (literal/projection shapes synthesized by analyzeTypedValue). Map
// Types and dynamic inputs report known=false.
func mergedAsInputFields(input TypeDescriptor) (fields map[string]FieldContract, ordered []string, known bool) {
	if input.Object != nil && !input.Object.Array {
		return input.Object.Fields, input.Object.OrderedFields, true
	}
	valueType := input.Type
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType != nil && valueType.Kind() == reflect.Struct {
		if contract := ObjectContractFromStructType(valueType, false); contract != nil {
			return contract.Fields, contract.OrderedFields, true
		}
	}
	return nil, nil, false
}

// cloneObjectContractFields clones a contract (or starts a fresh one
// from bare fields) so appending the merged name never mutates the
// input descriptor's contract, which may be shared (e.g. cached
// pipeline contracts).
func cloneObjectContractFields(original *ObjectContract, fields map[string]FieldContract, ordered []string) *ObjectContract {
	clonedFields := make(map[string]FieldContract, len(fields)+1)
	maps.Copy(clonedFields, fields)
	clonedOrdered := slices.Clone(ordered)
	if original == nil {
		return &ObjectContract{Fields: clonedFields, OrderedFields: clonedOrdered}
	}
	clone := *original
	clone.Fields = clonedFields
	clone.OrderedFields = clonedOrdered
	// HasDynamicSpread is preserved: dynamic spread keys in the input
	// payload survive adding the merged key.
	return &clone
}

func descriptorTypeLabel(descriptor TypeDescriptor) string {
	if descriptor.Type != nil {
		return descriptor.Type.String()
	}
	if descriptor.Object != nil && descriptor.Object.SchemaName != "" {
		return descriptor.Object.SchemaName
	}
	return ""
}

// validatePipeStepAsMerge enforces the pipeline-scoped :as=name rules
// for one step: never both :as= and a postfix `as` binding on the same
// step (one result, one name), and no duplicate :as= name within one
// pipeline. Names are recorded in seen for later steps.
func validatePipeStepAsMerge(inner Expr, binding *BindingExpr, seen map[string]struct{}) error {
	mergeName, mergePos, hasMerge := nodeAsMergeName(inner)
	if !hasMerge {
		return nil
	}
	if binding != nil {
		return SourceError(mergePos, "step uses both :as=%s and postfix `as %s`; one result, one name — drop one", mergeName, binding.Name)
	}
	if err := validateAsMergeName(mergeName, mergePos); err != nil {
		return err
	}
	if _, exists := seen[mergeName]; exists {
		return SourceError(mergePos, "duplicate :as= name %q in pipeline", mergeName)
	}
	seen[mergeName] = struct{}{}
	return nil
}

// validateAsMergeName enforces the same identifier rules as postfix
// bindings for :as= names, through the single binding-name SSOT
// (ValidateExpressionBindingName, shared with `as name`, the source
// modifier and the generated path), so every path rejects identical
// names — including reserved words — with the same rules. Empty is
// rejected first so ":as" and ":as=" share one diagnostic.
func validateAsMergeName(name string, pos Position) error {
	if name == "" {
		return SourceError(pos, ":as= requires a name (e.g. :as=decision)")
	}
	if err := ValidateExpressionBindingName(name); err != nil {
		return SourceError(pos, ":as= name %q: %v", name, err)
	}
	return nil
}

// decoratedAsMergeName reports a :as=name modifier attached to a
// non-atom step (a DecoratedExpr), mirroring atomAsMergeName's
// "name=value" raw form; a bare ":as" yields an empty name.
func decoratedAsMergeName(decorated *DecoratedExpr) (name string, pos Position, found bool) {
	for _, raw := range decorated.Modifiers {
		modifierName, value, hasValue := strings.Cut(raw, "=")
		if modifierName != "as" {
			continue
		}
		if !hasValue {
			return "", decorated.Pos, true
		}
		return value, decorated.Pos, true
	}
	return "", Position{}, false
}

// descriptorIsMapPayload reports whether the payload flowing into a
// step is statically a map[string]any payload, which :as= merging
// requires exactly (projection-created maps are map[string]any).
// Dynamic (unknown-shape) payloads pass: the runtime guard in
// flowruntime.NewAsMerge is the defensive invariant there. Every
// other known shape — structs and non-map[string]any maps such as
// map[string]string — is rejected: merging must never convert or
// flatten a typed value into map[string]any.
func descriptorIsMapPayload(descriptor TypeDescriptor, fromProjection bool) bool {
	if fromProjection {
		return true
	}
	valueType := descriptor.Type
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	// A statically known map type must be exactly map[string]any;
	// this check precedes the dynamic pass below because
	// descriptorIsDynamic treats every map kind as dynamic.
	if valueType != nil && valueType.Kind() == reflect.Map {
		return valueType == reflect.TypeFor[map[string]any]()
	}
	if descriptorIsDynamic(descriptor) {
		return true
	}
	if descriptor.Object != nil && !descriptor.Object.Array {
		// Object contracts describe map/projection shapes; a struct
		// contract (schemaName set from a Go struct) still carries a
		// struct Type, handled above. Contract-only shapes are maps.
		return valueType == nil
	}
	return false
}

func atomDisplayName(node Expr) string {
	if atom, ok := node.(*Atom); ok && atom != nil && atom.Name != "" {
		return atom.Name
	}
	return "step"
}

func descriptorFieldNames(descriptor TypeDescriptor) []string {
	names := make(map[string]struct{})
	if descriptor.Object != nil {
		for name := range descriptor.Object.Fields {
			names[name] = struct{}{}
		}
	}
	valueType := descriptor.Type
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType != nil && valueType.Kind() == reflect.Struct {
		if contract := ObjectContractFromStructType(valueType, false); contract != nil {
			for name := range contract.Fields {
				names[name] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	return result
}

func stateReplacingAction(resolver CapabilityResolver, node Expr) (actionName string, position Position, replaces bool) {
	atom, ok := node.(*Atom)
	if !ok || atom == nil || atom.Name == "" {
		return "", Position{}, false
	}
	if atom.Name == "schema.validate" || strings.HasSuffix(atom.Name, ".validate") || isIdentityAction(resolver, atom) {
		return "", Position{}, false
	}
	if resolver != nil {
		if act, exists := resolver.Action(atom.Name); exists {
			if meta := act.Describe(); meta != nil && slices.Contains(meta.Tags, "preserves_input") {
				return "", Position{}, false
			}
		}
	}
	return atom.Name, atom.Pos, true
}

func isProjectionOutput(node Expr) bool {
	for {
		switch current := node.(type) {
		case *BindingExpr:
			node = current.Inner
		case *DecoratedExpr:
			node = current.Inner
		default:
			_, ok := node.(TypedProjectionOutput)
			return ok
		}
	}
}

func analyzeTypedExpressionNode(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, error) {
	switch current := node.(type) {
	case *Atom:
		return TypeDescriptor{}, analyzeTypedAtomValues(ctx, current)
	case *LiteralExpr:
		if current.Val != nil {
			return TypeDescriptor{Type: reflect.TypeOf(current.Val)}, nil
		}
	case *ValueExpr:
		return analyzeTypedValue(ctx, current.Pos, current.Value)
	case *ProjectionExpr:
		return analyzeTypedProjection(ctx, current)
	case *ParallelExpr:
		return analyzeTypedParallel(ctx, current)
	case *FallbackExpr:
		return analyzeTypedFallback(ctx, current)
	case *ConditionalExpr:
		return analyzeTypedConditional(ctx, current)
	case *LoopExpr:
		return analyzeTypedLoop(ctx, current)
	case *AssertExpr:
		return analyzeTypedAssert(ctx, current)
	default:
		return analyzeTypedUnknownChildren(ctx, node)
	}
	return TypeDescriptor{}, nil
}

func analyzeTypedProjection(ctx TypeAnalysisContext, projection *ProjectionExpr) (TypeDescriptor, error) {
	if projection.TypeCheck == nil {
		return TypeDescriptor{}, nil
	}
	descriptor, err := projection.TypeCheck(ctx)
	if err == nil {
		projection.Validated = true
	}
	return descriptor, err
}

func analyzeTypedParallel(ctx TypeAnalysisContext, parallel *ParallelExpr) (TypeDescriptor, error) {
	for _, branch := range parallel.Branches {
		branchContext := ctx
		branchContext.Bindings = cloneTypeBindings(ctx.Bindings)
		branchContext.PipelineBindings = clonePipelineBindingNames(ctx.PipelineBindings)
		if _, err := analyzeTypedNode(branchContext, branch); err != nil {
			return TypeDescriptor{}, err
		}
	}
	return TypeDescriptor{Type: reflect.TypeFor[map[string]any]()}, nil
}

func analyzeTypedFallback(ctx TypeAnalysisContext, fallback *FallbackExpr) (TypeDescriptor, error) {
	left, err := analyzeTypedNode(ctx, fallback.L)
	if err != nil {
		return TypeDescriptor{}, err
	}
	right, err := analyzeTypedNode(ctx, fallback.R)
	if err != nil {
		return TypeDescriptor{}, err
	}
	return UnifyBranchTypesInContext(ctx, fallback.Pos, "fallback branches", left, right)
}

func analyzeTypedConditional(ctx TypeAnalysisContext, conditional *ConditionalExpr) (TypeDescriptor, error) {
	condition, err := analyzeTypedNode(ctx, conditional.Cond)
	if err != nil {
		return TypeDescriptor{}, err
	}
	if condition.Type != nil && condition.Type.Kind() != reflect.Bool && condition.Type.Kind() != reflect.Interface {
		return TypeDescriptor{}, xerr.Validation("invalid conditional condition", SourceError(conditional.Pos, "conditional: condition must be bool, got %s", condition.Type))
	}
	thenType, err := analyzeTypedNode(ctx, conditional.Then)
	if err != nil {
		return TypeDescriptor{}, err
	}
	if conditional.Else == nil {
		return TypeDescriptor{}, nil
	}
	elseType, err := analyzeTypedNode(ctx, conditional.Else)
	if err != nil {
		return TypeDescriptor{}, err
	}
	return UnifyBranchTypesInContext(ctx, conditional.Pos, "conditional branches", thenType, elseType)
}

func analyzeTypedLoop(ctx TypeAnalysisContext, loop *LoopExpr) (TypeDescriptor, error) {
	output, err := analyzeTypedNode(ctx, loop.Body)
	if err != nil {
		return TypeDescriptor{}, err
	}
	if ctx.CheckExpression != nil {
		conditionContext := ctx
		conditionContext.Input = output
		condition, err := ctx.CheckExpression(loop.Until, conditionContext, loop.Pos)
		if err != nil {
			return TypeDescriptor{}, err
		}
		if condition.Type != nil && condition.Type.Kind() != reflect.Bool && condition.Type.Kind() != reflect.Interface {
			return TypeDescriptor{}, xerr.Validation("invalid loop condition", SourceError(loop.Pos, "loop: until condition must be bool, got %s", condition.Type))
		}
	}
	return output, nil
}

func analyzeTypedAssert(ctx TypeAnalysisContext, assertion *AssertExpr) (TypeDescriptor, error) {
	if ctx.CheckExpression != nil {
		condition, err := ctx.CheckExpression(assertion.Condition, ctx, assertion.Pos)
		if err != nil {
			return TypeDescriptor{}, err
		}
		if condition.Type != nil && condition.Type.Kind() != reflect.Bool && condition.Type.Kind() != reflect.Interface {
			return TypeDescriptor{}, xerr.Validation("invalid assertion condition", SourceError(assertion.Pos, "assert: condition must be bool, got %s", condition.Type))
		}
		if assertion.MessageExpression != "" {
			message, err := ctx.CheckExpression(assertion.MessageExpression, ctx, assertion.Pos)
			if err != nil {
				return TypeDescriptor{}, err
			}
			if message.Type != nil && message.Type.Kind() != reflect.String && message.Type.Kind() != reflect.Interface {
				return TypeDescriptor{}, xerr.Validation("invalid assertion message", SourceError(assertion.Pos, "assert: message expression must return string, got %s", message.Type))
			}
		}
	}
	return ctx.Input, nil
}

//nolint:gocyclo // Validates all direct, named, parameter-map, and spread paths for Secret flow.
func analyzeTypedAtomValues(ctx TypeAnalysisContext, atom *Atom) error {
	if atom == nil {
		return nil
	}
	for _, field := range ctx.ArgSchemas[atom.Name] {
		if field.Kind == ArgSecret {
			atom.SecretArgBoundary = true
			break
		}
	}
	if atom.DirectInput != nil {
		descriptor, err := analyzeTypedValue(ctx, atom.Pos, atom.DirectInput)
		if err != nil {
			return err
		}
		if descriptorContainsSecret(descriptor) {
			if !atom.SecretBoundary || !secret.FitsType(descriptor.Type, atom.SecretRequestType) {
				return secretBoundaryError(atom.Pos, atom.Name)
			}
		}
	}
	if atom.NamedPipelineArgs || atom.SecretBoundary && atom.HasArgumentObject {
		descriptor, err := analyzeTypedNamedPayload(ctx, atom)
		if err != nil {
			return err
		}
		if descriptorContainsSecret(descriptor) &&
			(!atom.SecretBoundary || !secret.FitsType(descriptor.Type, atom.SecretRequestType)) {
			return secretBoundaryError(atom.Pos, atom.Name)
		}
		return nil
	}
	kinds := make(map[string]ArgKind, len(ctx.ArgSchemas[atom.Name]))
	for _, field := range ctx.ArgSchemas[atom.Name] {
		kinds[field.Name] = field.Kind
	}
	keys := make([]string, 0, len(atom.Args))
	for key := range atom.Args {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		descriptor, err := analyzeTypedValue(ctx, atom.Pos, atom.Args[key])
		if err != nil {
			return err
		}
		kind := kinds[key]
		if kind == ArgSecret {
			if !secret.IsSecretType(descriptor.Type) {
				return SourceError(atom.Pos, "%s.%s: secret parameter requires a statically typed secret value", atom.Name, key)
			}
			continue
		}
		if descriptorContainsSecret(descriptor) {
			return secretBoundaryError(atom.Pos, atom.Name+"."+key)
		}
	}
	paramKeys := make([]string, 0, len(atom.ParamValues))
	for key := range atom.ParamValues {
		paramKeys = append(paramKeys, key)
	}
	slices.Sort(paramKeys)
	for _, key := range paramKeys {
		value := atom.ParamValues[key]
		valueType := reflect.TypeOf(value)
		kind := kinds[key]
		if secret.TypeContains(valueType) {
			if kind != ArgSecret || !secret.IsSecretType(valueType) {
				return secretBoundaryError(atom.Pos, atom.Name+"."+key)
			}
		} else if kind == ArgSecret {
			return SourceError(atom.Pos, "%s.%s: secret parameter requires a typed secret value", atom.Name, key)
		}
	}
	for _, spread := range atom.ArgSpreads {
		descriptor, err := analyzeTypedValue(ctx, atom.Pos, spread)
		if err != nil {
			return err
		}
		if descriptorContainsSecret(descriptor) {
			return SourceError(atom.Pos, "%s: secret values cannot be supplied through argument-map spreads", atom.Name)
		}
		for _, kind := range kinds {
			if kind == ArgSecret {
				return SourceError(atom.Pos, "%s: secret parameters must be passed directly, not through a spread", atom.Name)
			}
		}
	}
	return nil
}

func analyzeTypedNamedPayload(ctx TypeAnalysisContext, atom *Atom) (TypeDescriptor, error) {
	if len(atom.ArgSpreads) > 0 {
		return TypeDescriptor{}, SourceError(atom.Pos, "%s: argument-map spreads are not allowed for a secret-typed pipeline request", atom.Name)
	}
	fields := make([]reflect.StructField, 0, len(atom.Params)+len(atom.ParamValues)+len(atom.Args))
	containsSecret := false
	addField := func(name string, value TypeDescriptor) {
		fieldType := value.Type
		if fieldType == nil {
			fieldType = reflect.TypeFor[any]()
		}
		fields = append(fields, reflect.StructField{
			Name: fmt.Sprintf("Field%d", len(fields)),
			Type: fieldType,
			Tag:  reflect.StructTag("json:" + strconv.Quote(name)),
		})
		containsSecret = containsSecret || descriptorContainsSecret(value)
	}
	paramKeys := make([]string, 0, len(atom.Params))
	for key := range atom.Params {
		paramKeys = append(paramKeys, key)
	}
	slices.Sort(paramKeys)
	for _, key := range paramKeys {
		addField(key, TypeDescriptor{Type: reflect.TypeFor[string]()})
	}
	valueKeys := make([]string, 0, len(atom.ParamValues))
	for key := range atom.ParamValues {
		valueKeys = append(valueKeys, key)
	}
	slices.Sort(valueKeys)
	for _, key := range valueKeys {
		addField(key, TypeDescriptor{Type: reflect.TypeOf(atom.ParamValues[key])})
	}
	argKeys := make([]string, 0, len(atom.Args))
	for key := range atom.Args {
		argKeys = append(argKeys, key)
	}
	slices.Sort(argKeys)
	for _, key := range argKeys {
		value, err := analyzeTypedValue(ctx, atom.Pos, atom.Args[key])
		if err != nil {
			return TypeDescriptor{}, err
		}
		addField(key, value)
	}
	return TypeDescriptor{Type: reflect.StructOf(fields), ContainsSecret: containsSecret}, nil
}

func hasExplicitArguments(atom *Atom) bool {
	if atom == nil {
		return false
	}
	return atom.HasArgumentObject ||
		len(atom.Params) > 0 ||
		len(atom.ParamValues) > 0 ||
		len(atom.Args) > 0 ||
		len(atom.ArgSpreads) > 0
}

func collectProvidedArgumentTypes(ctx TypeAnalysisContext, atom *Atom) (map[string]TypeDescriptor, error) {
	provided := make(map[string]TypeDescriptor, len(atom.Params)+len(atom.ParamValues)+len(atom.Args))
	for key := range atom.Params {
		provided[key] = TypeDescriptor{Type: reflect.TypeFor[string]()}
	}
	for key, value := range atom.ParamValues {
		provided[key] = TypeDescriptor{Type: reflect.TypeOf(value)}
	}
	for key, value := range atom.Args {
		descriptor, err := analyzeTypedValue(ctx, atom.Pos, value)
		if err != nil {
			return nil, err
		}
		provided[key] = descriptor
	}
	return provided, nil
}

func argumentContractProblems(object *ObjectContract, provided map[string]TypeDescriptor) (unknown, missing []string) {
	for key := range provided {
		if _, exists := object.Fields[key]; !exists {
			unknown = append(unknown, key)
		}
	}
	for _, name := range object.OrderedFields {
		if !object.Fields[name].Required {
			continue
		}
		if _, exists := provided[name]; !exists {
			missing = append(missing, name)
		}
	}
	slices.Sort(unknown)
	slices.Sort(missing)
	return unknown, missing
}

func validateNamedArgumentContract(ctx TypeAnalysisContext, atom *Atom, contract CapabilityContract) error {
	object := contract.Input.Object
	if object == nil || object.Array || len(atom.ArgSpreads) > 0 {
		return nil
	}
	provided, err := collectProvidedArgumentTypes(ctx, atom)
	if err != nil {
		return err
	}
	unknown, missing := argumentContractProblems(object, provided)
	label := object.SchemaName
	if label == "" {
		label = "request schema"
	}
	strictUnknown := object.Strict || ctx.StrictTypes
	if len(unknown) > 0 && !strictUnknown && ctx.Warn != nil {
		ctx.Warn(CompileWarning{
			Position: atom.Pos,
			Kind:     "warning",
			Message: fmt.Sprintf("%s: unknown argument(s) for %s: %s; this will become an error with strict types",
				atom.Name, label, strings.Join(unknown, ", ")),
		})
	}
	if !strictUnknown {
		unknown = nil
	}
	if len(unknown) == 0 && len(missing) == 0 {
		return validateProvidedArgumentFields(atom, contract, object, provided, label, false, ctx.StrictTypes)
	}
	details := make([]string, 0, 2)
	if len(unknown) > 0 {
		details = append(details, "unknown argument(s): "+strings.Join(unknown, ", "))
	}
	if len(missing) > 0 {
		details = append(details, "missing required fields: "+strings.Join(missing, ", "))
	}
	return SourceError(atom.Pos, "%s: expected %s; %s; help: call %s with named fields or pass a %s value with { ... } -> %s",
		atom.Name, label, strings.Join(details, "; "), atom.Name, label, atom.Name)
}

func validateExplicitArgumentTypes(ctx TypeAnalysisContext, atom *Atom, contract CapabilityContract) error {
	object := contract.Input.Object
	if object == nil || object.Array || len(atom.ArgSpreads) > 0 {
		return nil
	}
	provided, err := collectProvidedArgumentTypes(ctx, atom)
	if err != nil {
		return err
	}
	label := object.SchemaName
	if label == "" {
		label = "request schema"
	}
	return validateProvidedArgumentFields(atom, contract, object, provided, label, true, ctx.StrictTypes)
}

func validateProvidedArgumentFields(atom *Atom, contract CapabilityContract, object *ObjectContract, provided map[string]TypeDescriptor, label string, relaxed, strict bool) error {
	keys := make([]string, 0, len(provided))
	for key := range provided {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		field, exists := object.Fields[key]
		if !exists {
			continue
		}
		if handled, err := validateNumericLiteralArgument(key, atom.Args[key], field.Type); handled {
			if err != nil {
				return SourceError(atom.Pos, "%s: expected %s; %s", atom.Name, label, err.Error())
			}
			continue
		}
		expected := TypeDescriptor{
			Type:            field.Type,
			Object:          field.Nested,
			ExplicitDynamic: field.ExplicitDynamic,
		}
		if strict {
			if err := requireStrictKnownValue(provided[key], expected, "argument "+strconv.Quote(key), contract.Name); err != nil {
				return SourceError(atom.Pos, "%s: expected %s; %s", atom.Name, label, err.Error())
			}
			if field.Nested != nil {
				if literal := atom.Args[key]; literal != nil {
					if err := validateLiteralObjectContract(literal, field.Nested, "field "+strconv.Quote(key)); err != nil {
						return SourceError(atom.Pos, "%s: expected %s; %s", atom.Name, label, err.Error())
					}
				}
				providedObject := provided[key].Object
				if providedObject == nil && isSliceOrArrayType(provided[key].Type) {
					providedObject = objectContractFromType(provided[key].Type, false)
				}
				if isSliceOrArrayType(field.Type) && providedObject != nil && providedObject.Array {
					providedObject = providedObject.ItemObject
				}
				if providedObject != nil {
					if err := validateStrictObjectContracts(providedObject, field.Nested, contract.Name, "field "+strconv.Quote(key)); err != nil {
						return SourceError(atom.Pos, "%s: expected %s; %s", atom.Name, label, err.Error())
					}
				}
			}
		}
		var err error
		if relaxed {
			err = requireArgumentCompatible(provided[key], expected, "argument "+strconv.Quote(key), contract.Name)
		} else {
			err = requireCompatible(provided[key], expected, "argument "+strconv.Quote(key), contract.Name)
		}
		if err != nil {
			return SourceError(atom.Pos, "%s: expected %s; %s", atom.Name, label, err.Error())
		}
	}
	return nil
}

func validateLiteralObjectContract(value *Value, object *ObjectContract, path string) error {
	if value == nil || object == nil {
		return nil
	}
	var hasSpread bool
	//nolint:exhaustive // Only map and slice literals expose nested object fields.
	switch value.Kind {
	case ValueSlice:
		for _, item := range value.Slice {
			if err := validateLiteralObjectContract(item, object, path+"[]"); err != nil {
				return err
			}
		}
		return nil
	case ValueMap:
		hasSpread = len(value.Spreads) > 0
	default:
		return nil
	}
	present := make(map[string]*Value, len(value.Map))
	unknown := make([]string, 0)
	for _, entry := range value.Map {
		if _, exists := object.Fields[entry.Key]; !exists {
			unknown = append(unknown, entry.Key)
			continue
		}
		present[entry.Key] = entry.Value
	}
	// A spread may supply required keys, but explicit entries remain checkable.
	missing := make([]string, 0)
	for _, name := range object.OrderedFields {
		if object.Fields[name].Required && !hasSpread {
			if _, exists := present[name]; !exists {
				missing = append(missing, name)
			}
		}
	}
	slices.Sort(unknown)
	slices.Sort(missing)
	details := make([]string, 0, 2)
	if len(unknown) > 0 {
		details = append(details, "unknown argument(s): "+strings.Join(unknown, ", "))
	}
	if len(missing) > 0 {
		details = append(details, "missing required fields: "+strings.Join(missing, ", "))
	}
	if len(details) > 0 {
		return fmt.Errorf("%s: %s", path, strings.Join(details, "; "))
	}
	for _, name := range object.OrderedFields {
		field := object.Fields[name]
		if field.Nested == nil {
			continue
		}
		if child, exists := present[name]; exists {
			if err := validateLiteralObjectContract(child, field.Nested, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateStrictPipelineBoundary(ctx TypeAnalysisContext, atom *Atom, contract CapabilityContract) error {
	if !ctx.StrictTypes || !contract.PipelineBoundary {
		return nil
	}
	position := Position{}
	if atom != nil {
		position = atom.Pos
	}
	if contract.UntypedInput && contract.UntypedOutput {
		return SourceError(position, "strict type mode: %s has an untyped request boundary and an untyped response boundary; declare both schemas (for example, @pipeline %s(request: Request): Response)",
			contract.Name, strings.TrimPrefix(contract.Name, "pipeline."))
	}
	if contract.UntypedInput {
		return SourceError(position, "strict type mode: %s has an untyped request boundary; declare a request type in the @pipeline signature", contract.Name)
	}
	if contract.UntypedOutput {
		return SourceError(position, "strict type mode: %s has an untyped response boundary; declare a response type in the @pipeline signature", contract.Name)
	}
	return nil
}

func validateStrictObjectDescriptor(provided TypeDescriptor, expected *ObjectContract, consumer string) error {
	if expected == nil || provided.Object == nil {
		return nil
	}
	return validateStrictObjectContracts(provided.Object, expected, consumer, "")
}

func validateStrictObjectContracts(provided, expected *ObjectContract, consumer, path string) error {
	if expected.Array || provided.Array {
		return validateStrictArrayContracts(provided, expected, consumer, path)
	}
	unknown := make([]string, 0)
	for name := range provided.Fields {
		if _, exists := expected.Fields[name]; !exists {
			unknown = append(unknown, name)
		}
	}
	missing := make([]string, 0)
	for _, name := range expected.OrderedFields {
		if !expected.Fields[name].Required {
			continue
		}
		if _, exists := provided.Fields[name]; !exists {
			missing = append(missing, name)
		}
	}
	slices.Sort(unknown)
	slices.Sort(missing)
	if len(unknown) > 0 || len(missing) > 0 {
		details := make([]string, 0, 2)
		if len(unknown) > 0 {
			details = append(details, "unknown argument(s): "+strings.Join(unknown, ", "))
		}
		if len(missing) > 0 {
			details = append(details, "missing required fields: "+strings.Join(missing, ", "))
		}
		if path != "" {
			return xerr.Validation(fmt.Sprintf("strict type mode: %s: %s: %s", consumer, path, strings.Join(details, "; ")))
		}
		return xerr.Validation(fmt.Sprintf("strict type mode: %s: %s", consumer, strings.Join(details, "; ")))
	}
	for _, name := range expected.OrderedFields {
		expectedField := expected.Fields[name]
		if expectedField.Nested == nil {
			continue
		}
		providedField, exists := provided.Fields[name]
		if !exists || providedField.Nested == nil {
			continue
		}
		childPath := "field " + strconv.Quote(name)
		if path != "" {
			childPath = path + "." + name
		}
		if err := validateStrictObjectContracts(providedField.Nested, expectedField.Nested, consumer, childPath); err != nil {
			return err
		}
	}
	return nil
}

func validateStrictArrayContracts(provided, expected *ObjectContract, consumer, path string) error {
	if !expected.Array || !provided.Array || provided.ItemObject == nil || expected.ItemObject == nil {
		return nil
	}
	childPath := path + "[]"
	if path == "" {
		childPath = "[]"
	}
	return validateStrictObjectContracts(provided.ItemObject, expected.ItemObject, consumer, childPath)
}

func requireStrictKnownValue(produced, consumed TypeDescriptor, producer, consumer string) error {
	if produced.Diverges || produced.ExplicitDynamic || produced.RuntimeInput || produced.Type != nil {
		return nil
	}
	if consumed.ExplicitDynamic || consumed.Type == nil ||
		consumed.Type.Kind() == reflect.Interface && consumed.Type.NumMethod() == 0 {
		return nil
	}
	return xerr.Validation("contract mismatch " + producer + " -> " + consumer +
		": strict type mode requires a statically known value type")
}

func validateStrictPipelineBodyOutput(ctx TypeAnalysisContext, output TypeDescriptor, expected *TypeDescriptor, pos Position) error {
	if !ctx.StrictTypes || expected == nil {
		return nil
	}
	wrap := func(err error) error {
		if err == nil {
			return nil
		}
		if _, positioned := PositionOf(err); positioned {
			return err
		}
		if pos.File == "" && pos.Line == 0 {
			return err
		}
		return SourceError(pos, "%w", err)
	}
	expectedDescriptor := *expected
	consumer := "response schema"
	if expectedDescriptor.Object != nil && expectedDescriptor.Object.SchemaName != "" {
		consumer += " " + expectedDescriptor.Object.SchemaName
	}
	if err := requireStrictKnownValue(output, expectedDescriptor, "pipeline body", consumer); err != nil {
		return wrap(err)
	}
	if output.Object != nil && expectedDescriptor.Object != nil {
		if err := validateStrictObjectContracts(output.Object, expectedDescriptor.Object, consumer, ""); err != nil {
			return wrap(err)
		}
	}
	return wrap(requireCompatible(output, expectedDescriptor, "pipeline body", consumer))
}

func validateNumericLiteralArgument(key string, literal *Value, expected reflect.Type) (bool, error) {
	if literal == nil || literal.Kind != ValueNumber || expected == nil {
		return false, nil
	}
	for expected.Kind() == reflect.Pointer {
		expected = expected.Elem()
	}
	switch kind := expected.Kind(); {
	case kind >= reflect.Int && kind <= reflect.Int64:
		return true, validateSignedIntegerLiteral(key, literal.Num, expected)
	case kind >= reflect.Uint && kind <= reflect.Uintptr:
		return true, validateUnsignedIntegerLiteral(key, literal.Num, expected)
	case kind == reflect.Float32 || kind == reflect.Float64:
		return true, validateFloatLiteral(key, literal.Num, expected)
	default:
		return false, nil
	}
}

func validateSignedIntegerLiteral(key string, number float64, expected reflect.Type) error {
	if !isIntegerNumber(number) {
		return fmt.Errorf("argument %q: expected integer, got %v", key, number)
	}
	limit := math.Ldexp(1, expected.Bits()-1)
	if number < -limit || number >= limit {
		return fmt.Errorf("argument %q: %v is out of range for %s", key, number, expected)
	}
	return nil
}

func validateUnsignedIntegerLiteral(key string, number float64, expected reflect.Type) error {
	if !isIntegerNumber(number) || number < 0 {
		return fmt.Errorf("argument %q: expected unsigned integer, got %v", key, number)
	}
	if limit := math.Ldexp(1, expected.Bits()); number >= limit {
		return fmt.Errorf("argument %q: %v is out of range for %s", key, number, expected)
	}
	return nil
}

func validateFloatLiteral(key string, number float64, expected reflect.Type) error {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return fmt.Errorf("argument %q: %v is not representable as %s", key, number, expected)
	}
	if expected.Kind() == reflect.Float32 && math.Abs(number) > math.MaxFloat32 {
		return fmt.Errorf("argument %q: %v is not representable as %s", key, number, expected)
	}
	return nil
}

// requireArgumentCompatible is the conservative check for explicit arguments
// of ordinary actions, whose runtime payload merges the current input and
// accepts JSON coercions. It rejects known JSON-shape mismatches but leaves
// numeric widening and unknown/interface values to the runtime contract.
func requireArgumentCompatible(produced, expected TypeDescriptor, producer, consumer string) error {
	if produced.ExplicitDynamic || expected.ExplicitDynamic || produced.Type == nil || expected.Type == nil {
		return nil
	}
	producedType, expectedType := produced.Type, expected.Type
	for producedType.Kind() == reflect.Pointer {
		producedType = producedType.Elem()
	}
	for expectedType.Kind() == reflect.Pointer {
		expectedType = expectedType.Elem()
	}
	if producedType.Kind() == reflect.Interface || expectedType.Kind() == reflect.Interface {
		return nil
	}
	if isNumericKind(producedType.Kind()) && isNumericKind(expectedType.Kind()) {
		return nil
	}
	producedShape, expectedShape := jsonShape(producedType), jsonShape(expectedType)
	if producedShape == reflect.Invalid || expectedShape == reflect.Invalid || producedShape == expectedShape {
		return nil
	}
	return xerr.Validation(fmt.Sprintf("contract mismatch %s -> %s: JSON value type %s is not compatible with %s",
		producer, consumer, producedType, expectedType))
}

func analyzeTypedValue(ctx TypeAnalysisContext, pos Position, value *Value) (TypeDescriptor, error) {
	if value == nil {
		return TypeDescriptor{}, nil
	}
	return analyzeTypedValueUncached(ctx, pos, value)
}

//nolint:gocyclo // Handles each DSL value form with fail-closed Secret typing rules.
func analyzeTypedValueUncached(ctx TypeAnalysisContext, pos Position, value *Value) (TypeDescriptor, error) {
	if value == nil {
		return TypeDescriptor{}, nil
	}
	var descriptor TypeDescriptor
	switch value.Kind {
	case ValueExpression:
		if ctx.CheckExpression == nil {
			if contextContainsSecret(ctx) {
				return TypeDescriptor{}, SourceError(pos, "secret flow cannot be verified without a typed expression checker")
			}
			return TypeDescriptor{}, nil
		}
		var err error
		descriptor, err = ctx.CheckExpression(value.Expression, ctx, pos)
		if err != nil {
			return TypeDescriptor{}, err
		}
	case ValueRef:
		if value.Ref == "" {
			return ctx.Input, nil
		}
		if strings.HasPrefix(value.Ref, "config.") ||
			strings.HasPrefix(value.Ref, "flag.") || strings.HasPrefix(value.Ref, "arg.") {
			return TypeDescriptor{Type: reflect.TypeFor[string]()}, nil
		}
		if ctx.CheckExpression == nil {
			if contextContainsSecret(ctx) {
				return TypeDescriptor{}, SourceError(pos, "secret flow cannot be verified without a typed expression checker")
			}
			return TypeDescriptor{}, nil
		}
		var err error
		descriptor, err = ctx.CheckExpression(value.Ref, ctx, pos)
		if err != nil {
			return TypeDescriptor{}, err
		}
	case ValueMap:
		fields := make([]reflect.StructField, 0, len(value.Map))
		containsSecret := false
		for _, spread := range value.Spreads {
			child, err := analyzeTypedValue(ctx, pos, spread)
			if err != nil {
				return TypeDescriptor{}, err
			}
			containsSecret = containsSecret || descriptorContainsSecret(child)
		}
		for index, entry := range value.Map {
			child, err := analyzeTypedValue(ctx, pos, entry.Value)
			if err != nil {
				return TypeDescriptor{}, err
			}
			fieldType := child.Type
			if fieldType == nil {
				fieldType = reflect.TypeFor[any]()
			}
			fields = append(fields, reflect.StructField{
				Name: fmt.Sprintf("Field%d", index), Type: fieldType,
				// A literal key is always present in the produced value, so
				// the synthesized field is required; contract derivation
				// (Required from the validate tag) then matches Flow
				// semantics for downstream consumers such as selection.
				Tag: reflect.StructTag("json:" + strconv.Quote(entry.Key) + " validate:\"required\""),
			})
			containsSecret = containsSecret || descriptorContainsSecret(child)
		}
		if len(value.Spreads) > 0 {
			descriptor = TypeDescriptor{Type: reflect.TypeFor[map[string]any](), ContainsSecret: containsSecret}
		} else {
			descriptor = TypeDescriptor{Type: reflect.StructOf(fields), ContainsSecret: containsSecret}
		}
	case ValueSlice:
		elementType := reflect.TypeFor[any]()
		containsSecret := false
		if len(value.Slice) > 0 {
			first, err := analyzeTypedValue(ctx, pos, value.Slice[0])
			if err != nil {
				return TypeDescriptor{}, err
			}
			if first.Type != nil {
				elementType = first.Type
			}
			containsSecret = descriptorContainsSecret(first)
			for _, item := range value.Slice[1:] {
				current, err := analyzeTypedValue(ctx, pos, item)
				if err != nil {
					return TypeDescriptor{}, err
				}
				containsSecret = containsSecret || descriptorContainsSecret(current)
				if current.Type == nil || current.Type != elementType {
					elementType = reflect.TypeFor[any]()
				}
			}
		}
		descriptor = TypeDescriptor{
			Type:           reflect.SliceOf(elementType),
			ContainsSecret: containsSecret,
			EmptySlice:     len(value.Slice) == 0,
		}
	case ValueTyped:
		descriptor.Type = reflect.TypeOf(value.Typed)
	case ValueString, ValueBare:
		descriptor.Type = reflect.TypeFor[string]()
	case ValueNumber:
		descriptor.Type = reflect.TypeFor[float64]()
	case ValueBool:
		descriptor.Type = reflect.TypeFor[bool]()
	case ValueNull:
		return TypeDescriptor{}, nil
	}
	descriptor.ContainsSecret = descriptor.ContainsSecret || secret.TypeContains(descriptor.Type)
	return ensureStrictObjectContract(ctx, descriptor), nil
}

func descriptorContainsSecret(descriptor TypeDescriptor) bool {
	return descriptor.ContainsSecret || secret.TypeContains(descriptor.Type)
}

func contextContainsSecret(ctx TypeAnalysisContext) bool {
	if descriptorContainsSecret(ctx.Input) {
		return true
	}
	if ctx.OriginalInput != nil && descriptorContainsSecret(*ctx.OriginalInput) {
		return true
	}
	for _, descriptor := range ctx.Bindings {
		if descriptorContainsSecret(descriptor) {
			return true
		}
	}
	return false
}

func secretBoundaryError(pos Position, consumer string) error {
	return SourceError(pos, "%s: secret values may only be delivered to a secret-typed action parameter or pipeline request", consumer)
}

func analyzeTypedUnknownChildren(ctx TypeAnalysisContext, node Expr) (TypeDescriptor, error) {
	// Unknown extension composites may still contain typed expressions. Their
	// child input semantics are extension-specific, so retain exact `as`
	// bindings but do not guess each child's current payload type.
	for _, child := range node.Children() {
		childContext := ctx
		childContext.Input = TypeDescriptor{}
		if _, err := analyzeTypedNode(childContext, child); err != nil {
			return TypeDescriptor{}, err
		}
	}
	return TypeDescriptor{}, nil
}

func validateInitialBindingCollisions(root Expr, bindings map[string]TypeDescriptor) error {
	if root == nil || len(bindings) == 0 {
		return nil
	}
	switch current := root.(type) {
	case *DecoratedExpr:
		return validateInitialBindingCollisions(current.Inner, bindings)
	case *BindingExpr:
		if _, exists := bindings[current.Name]; exists {
			return SourceError(current.Pos, "duplicate pipeline binding %q", current.Name)
		}
	case *PipeExpr:
		for _, step := range flattenPipe(current) {
			_, binding := unwrapBinding(step)
			if binding != nil {
				if _, exists := bindings[binding.Name]; exists {
					return SourceError(binding.Pos, "duplicate pipeline binding %q", binding.Name)
				}
			}
		}
	}
	return nil
}

func validateTypedPipelineInputRebinding(ctx TypeAnalysisContext, name string, pos Position) error {
	if _, exists := ctx.PipelineInputBindings[name]; exists {
		return SourceError(pos, "duplicate pipeline binding %q", name)
	}
	return nil
}

// applyBindingSelection validates a binding's selection block against the
// producer output descriptor and returns the slimmed descriptor. Known
// object shapes are checked field by field (unknown field = positioned
// compile error with a close-match suggestion); dynamic results defer to
// the runtime check and keep their descriptor. The slimmed descriptor is
// cached on the node for Build/codegen plan construction.
func applyBindingSelection(binding *BindingExpr, output TypeDescriptor) (TypeDescriptor, error) {
	if !binding.HasSelection() {
		return output, nil
	}
	fields, known := selectionKnownFields(output)
	if !known {
		binding.SetSelectionType(nil)
		binding.SetSelectionProducerType(nil)
		return output, nil
	}
	slimmedFields := make(map[string]FieldContract, len(binding.Selection))
	ordered := make([]string, 0, len(binding.Selection))
	for _, field := range binding.Selection {
		contract, exists := fields[field.Old]
		if !exists {
			return TypeDescriptor{}, SourceError(field.Pos,
				"selection field %q does not exist on the result of `as %s`%s; select a field the producing step returns",
				field.Old, binding.Name, closestFieldSuffix(field.Old, fields))
		}
		slimmed := contract
		slimmed.Name = field.New
		slimmedFields[field.New] = slimmed
		ordered = append(ordered, field.New)
	}
	// The slimmed runtime value is a map, but the descriptor must not claim
	// map[string]any as its Type: strict pipeline output validation compares
	// Types after contracts, and a map type would fail against a schema
	// struct type even when the slimmed contract matches exactly. Instead
	// synthesize a struct type for the slimmed shape (the same StructOf
	// approach projections use) so downstream field checks see the renamed
	// fields; when synthesis is impossible, leave Type nil and let the
	// Object contract alone decide strict validation.
	producerType := selectionProducerStructType(output)
	slimmedType := selectionSlimmedStructType(binding.Selection, fields, producerType)
	slimmed := TypeDescriptor{
		Type:            slimmedType,
		ContainsSecret:  output.ContainsSecret,
		RuntimeInput:    output.RuntimeInput,
		ExplicitDynamic: output.ExplicitDynamic,
		Object: &ObjectContract{
			SchemaName:    "selection",
			Strict:        true,
			Fields:        slimmedFields,
			OrderedFields: ordered,
		},
	}
	binding.SetSelectionType(&slimmed)
	binding.SetSelectionProducerType(producerType)
	return slimmed, nil
}

// selectionSlimmedStructType synthesizes a struct type for the slimmed
// selection shape from the producer field contracts, mirroring how
// projections synthesize output struct types. Field types come from the
// producer contracts; unknown field types fall back to any. Returns nil
// when synthesis is not possible (e.g. duplicate JSON names after rename
// are already rejected by the parser, and StructOf panics on invalid tags).
func selectionSlimmedStructType(selection []SelectionField, fields map[string]FieldContract, producerType reflect.Type) (result reflect.Type) {
	defer func() {
		if recover() != nil {
			result = nil
		}
	}()
	structFields := make([]reflect.StructField, 0, len(selection))
	for i, field := range selection {
		contract := fields[field.Old]
		fieldType := contract.Type
		if fieldType == nil && producerType != nil {
			if index, found := structFieldIndexByJSONName(producerType, field.Old); found {
				current := producerType
				for _, step := range index {
					for current.Kind() == reflect.Pointer {
						current = current.Elem()
					}
					if current.Kind() != reflect.Struct || step < 0 || step >= current.NumField() {
						current = nil
						break
					}
					current = current.Field(step).Type
				}
				fieldType = current
			}
		}
		if fieldType == nil {
			fieldType = reflect.TypeFor[any]()
		}
		tag := "json:\"" + field.New + "\""
		structFields = append(structFields, reflect.StructField{
			Name: fmt.Sprintf("Field%d", i),
			Type: fieldType,
			Tag:  reflect.StructTag(tag),
		})
	}
	if len(structFields) == 0 {
		return nil
	}
	return reflect.StructOf(structFields)
}

// selectionProducerStructType returns the producer struct type when the
// output is a (possibly pointer-wrapped) struct; plan builders resolve
// field index paths against it. Object-contract-only producers (projections)
// return nil and use name-based map lookup.
func selectionProducerStructType(output TypeDescriptor) reflect.Type {
	valueType := output.Type
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType != nil && valueType.Kind() == reflect.Struct {
		return valueType
	}
	return nil
}

// selectionKnownFields returns the producer's top-level fields when the
// output shape is statically known: an object contract, or a struct type
// (via its JSON field contract). Dynamic, scalar, slice, and stream outputs
// report known=false and defer to the runtime check.
func selectionKnownFields(output TypeDescriptor) (map[string]FieldContract, bool) {
	if output.Object != nil && !output.Object.Array && len(output.Object.Fields) > 0 {
		return output.Object.Fields, true
	}
	valueType := output.Type
	for valueType != nil && valueType.Kind() == reflect.Pointer {
		valueType = valueType.Elem()
	}
	if valueType != nil && valueType.Kind() == reflect.Struct {
		if contract := ObjectContractFromStructType(valueType, false); contract != nil && len(contract.Fields) > 0 {
			return contract.Fields, true
		}
	}
	return nil, false
}

func closestFieldSuffix(field string, fields map[string]FieldContract) string {
	best := ""
	bestDistance := 3 // suggest only within edit distance 2
	for name := range fields {
		if distance := editDistance(field, name); distance < bestDistance {
			best, bestDistance = name, distance
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", best)
}

// editDistance is a small Levenshtein distance over runes; selection blocks
// are tiny and this runs once at compile time.
func editDistance(left, right string) int {
	lr, rr := []rune(left), []rune(right)
	prev := make([]int, len(rr)+1)
	curr := make([]int, len(rr)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(lr); i++ {
		curr[0] = i
		for j := 1; j <= len(rr); j++ {
			cost := 1
			if lr[i-1] == rr[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(rr)]
}

func warnOnBindingShadowing(ctx TypeAnalysisContext, name string, pos Position) {
	if ctx.Warn == nil {
		return
	}
	if kind, collides := ExpressionBuiltinCollision(name); collides {
		ctx.Warn(CompileWarning{
			Position: pos,
			Kind:     "warning",
			Message:  fmt.Sprintf("alias %q shadows %s %q; rename it (for example, %q)", name, kind, name, name+"_value"),
		})
	}
}

func cloneTypeBindings(bindings map[string]TypeDescriptor) map[string]TypeDescriptor {
	if len(bindings) == 0 {
		return make(map[string]TypeDescriptor)
	}
	return maps.Clone(bindings)
}

func withPipelineBindingNames(ctx TypeAnalysisContext) TypeAnalysisContext {
	if ctx.PipelineBindings == nil {
		ctx.PipelineBindings = make(map[string]struct{}, len(ctx.Bindings))
		for name := range ctx.Bindings {
			if _, isPipelineInput := ctx.PipelineInputBindings[name]; isPipelineInput {
				continue
			}
			ctx.PipelineBindings[name] = struct{}{}
		}
		return ctx
	}
	ctx.PipelineBindings = clonePipelineBindingNames(ctx.PipelineBindings)
	return ctx
}

func clonePipelineBindingNames(names map[string]struct{}) map[string]struct{} {
	if names == nil {
		return nil
	}
	cloned := make(map[string]struct{}, len(names))
	for name := range names {
		cloned[name] = struct{}{}
	}
	return cloned
}
