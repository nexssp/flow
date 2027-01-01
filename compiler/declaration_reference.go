package compiler

import (
	"context"
	"strings"
)

// DeclarationResolver reports whether name identifies a visible declaration of
// one extension-owned kind. Implementations should treat meta as read-only.
type DeclarationResolver func(meta map[string]any, name string) bool

func validateDeclarationReferences(
	root Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
) error {
	return validateDeclarationReferencesWithBindings(root, argSchemas, resolvers, meta, nil)
}

func validateDeclarationReferencesWithBindings(
	root Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	initialBindings map[string]TypeDescriptor,
) error {
	return validateDeclarationReferencesWithContext(context.Background(), root, argSchemas, resolvers, meta, initialBindings)
}

func validateDeclarationReferencesWithContext(
	ctx context.Context,
	root Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	initialBindings map[string]TypeDescriptor,
) error {
	if root == nil {
		return nil
	}
	bindings := make(map[string]struct{}, len(initialBindings))
	for name := range initialBindings {
		bindings[name] = struct{}{}
	}
	return visitDeclarationReferences(ctx, root, argSchemas, resolvers, meta, bindings, nil)
}

func visitDeclarationReferences(
	ctx context.Context,
	node Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
	inputFields map[string]*Value,
) error {
	if node == nil {
		return nil
	}
	if provider, ok := node.(DeclarationReferenceChildProvider); ok {
		for _, child := range provider.DeclarationReferenceChildren(inputFields) {
			if err := visitDeclarationReferences(ctx, child.Expr, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings), child.InputFields); err != nil {
				return err
			}
		}
		return nil
	}
	switch current := node.(type) {
	case *PipeExpr:
		return visitDeclarationPipe(ctx, current, argSchemas, resolvers, meta, bindings, inputFields)
	case *BindingExpr:
		return visitDeclarationReferences(ctx, current.Inner, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings), inputFields)
	case *ParallelExpr:
		return visitDeclarationAlternatives(ctx, current.Branches, argSchemas, resolvers, meta, bindings, inputFields)
	case *FallbackExpr:
		return visitDeclarationAlternatives(ctx, []Expr{current.L, current.R}, argSchemas, resolvers, meta, bindings, inputFields)
	case *ConditionalExpr:
		return visitDeclarationAlternatives(ctx, []Expr{current.Cond, current.Then, current.Else}, argSchemas, resolvers, meta, bindings, inputFields)
	case *LoopExpr:
		return visitDeclarationReferences(ctx, current.Body, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings), inputFields)
	case *DecoratedExpr:
		return visitDeclarationReferences(ctx, current.Inner, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings), inputFields)
	}
	if atom, ok := node.(*Atom); ok {
		if err := validateAtomDeclarationReferences(ctx, atom, argSchemas, resolvers, meta, bindings, inputFields); err != nil {
			return err
		}
	}
	return visitDeclarationAlternatives(ctx, node.Children(), argSchemas, resolvers, meta, bindings, inputFields)
}

func visitDeclarationPipe(
	ctx context.Context,
	pipe *PipeExpr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
	inputFields map[string]*Value,
) error {
	visible := cloneDeclarationBindings(bindings)
	for _, step := range flattenPipe(pipe) {
		inner, binding := unwrapBinding(step)
		if err := visitDeclarationReferences(ctx, inner, argSchemas, resolvers, meta, visible, inputFields); err != nil {
			return err
		}
		inputFields = staticObjectValues(inner)
		if binding != nil {
			visible[binding.Name] = struct{}{}
		}
	}
	return nil
}

func visitDeclarationAlternatives(
	ctx context.Context,
	children []Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
	inputFields map[string]*Value,
) error {
	for _, child := range children {
		if err := visitDeclarationReferences(ctx, child, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings), inputFields); err != nil {
			return err
		}
	}
	return nil
}

func cloneDeclarationBindings(bindings map[string]struct{}) map[string]struct{} {
	cloned := make(map[string]struct{}, len(bindings))
	for name := range bindings {
		cloned[name] = struct{}{}
	}
	return cloned
}

func staticObjectValues(node Expr) map[string]*Value {
	if node == nil {
		return nil
	}
	if binding, ok := node.(*BindingExpr); ok {
		return staticObjectValues(binding.Inner)
	}
	switch current := node.(type) {
	case StaticObjectOutput:
		return cloneStaticValues(current.StaticObjectValues())
	case *DecoratedExpr:
		return staticObjectValues(current.Inner)
	case *FallbackExpr:
		return intersectStaticObjectValues(staticObjectValues(current.L), staticObjectValues(current.R))
	case *ConditionalExpr:
		return intersectStaticObjectValues(staticObjectValues(current.Then), staticObjectValues(current.Else))
	case *PipeExpr:
		steps := flattenPipe(current)
		if len(steps) == 0 {
			return nil
		}
		last, _ := unwrapBinding(steps[len(steps)-1])
		return staticObjectValues(last)
	default:
		return nil
	}
}

func cloneStaticValues(values map[string]*Value) map[string]*Value {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]*Value, len(values))
	for name, value := range values {
		if value == nil {
			continue
		}
		valueCopy := *value
		cloned[name] = &valueCopy
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func intersectStaticObjectValues(left, right map[string]*Value) map[string]*Value {
	if len(left) == 0 || len(right) == 0 {
		return nil
	}
	common := make(map[string]*Value)
	for name, leftValue := range left {
		if sameStaticDeclarationValue(leftValue, right[name]) {
			valueCopy := *leftValue
			common[name] = &valueCopy
		}
	}
	if len(common) == 0 {
		return nil
	}
	return common
}

func sameStaticDeclarationValue(left, right *Value) bool {
	if left == nil || right == nil || left.Kind != right.Kind {
		return false
	}
	switch left.Kind {
	case ValueString, ValueBare:
		return left.Str == right.Str
	case ValueNumber, ValueBool, ValueNull, ValueRef, ValueMap, ValueSlice, ValueTyped, ValueExpression:
		// Declaration validation only needs to know that every alternative
		// has this same non-string kind; its concrete value is irrelevant.
		return true
	}
	return false
}

func validateAtomDeclarationReferences(
	ctx context.Context,
	atom *Atom,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
	inputFields map[string]*Value,
) error {
	for _, field := range argSchemas[atom.Name] {
		if err := validateAtomDeclarationReference(ctx, atom, field, resolvers, meta, bindings, inputFields); err != nil {
			return err
		}
	}
	return nil
}

func validateAtomDeclarationReference(
	ctx context.Context,
	atom *Atom,
	field ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
	inputFields map[string]*Value,
) error {
	if field.DeclarationKind == "" {
		return nil
	}
	resolver := resolvers[field.DeclarationKind]
	position := atom.Pos
	value, present := atom.Args[field.Name]
	_, paramOverride := atom.Params[field.Name]
	_, paramValueOverride := atom.ParamValues[field.Name]
	if !present && !paramOverride && !paramValueOverride && len(atom.ArgSpreads) == 0 {
		value, present = inputFields[field.Name]
	}
	if value != nil && (value.Pos.File != "" || value.Pos.Line > 0 || value.Pos.Col > 0) {
		position = value.Pos
	}
	if resolver == nil {
		return SourceError(position, "%s.%s: no resolver registered for declaration kind %q", atom.Name, field.Name, field.DeclarationKind)
	}
	if !present || value == nil {
		return nil
	}
	dynamic, err := normalizeDeclarationSymbol(ctx, atom, field, value, meta, bindings, position)
	if err != nil || dynamic {
		return err
	}
	return validateStaticDeclarationValue(atom, field, value, resolver, meta, position)
}

func normalizeDeclarationSymbol(
	ctx context.Context,
	atom *Atom,
	field ArgFieldSpec,
	value *Value,
	meta map[string]any,
	bindings map[string]struct{},
	position Position,
) (bool, error) {
	if value.Kind != ValueBare {
		return false, nil
	}
	if symbol, ok := resolveSymbolValue(ctx, meta, value.Str); ok {
		name, isString := symbol.(string)
		if !isString {
			return false, SourceError(position, "%s.%s: expected a %s declaration reference as a string, got %T", atom.Name, field.Name, field.DeclarationKind, symbol)
		}
		value.Str = name
		return false, nil
	}
	if !isDynamicDeclarationExpression(value.Str, bindings) {
		return false, nil
	}
	value.Kind = ValueExpression
	value.Expression = value.Str
	value.Str = ""
	return true, nil
}

func validateStaticDeclarationValue(
	atom *Atom,
	field ArgFieldSpec,
	value *Value,
	resolver DeclarationResolver,
	meta map[string]any,
	position Position,
) error {
	switch value.Kind {
	case ValueString, ValueBare:
		if value.Str == "" {
			return SourceError(position, "%s: %s name is required", atom.Name, field.DeclarationKind)
		}
		if !resolver(meta, value.Str) {
			return SourceError(position, "%s.%s: unknown %s %q", atom.Name, field.Name, field.DeclarationKind, value.Str)
		}
		value.Kind = ValueString
	case ValueRef, ValueExpression:
		// Dynamic values remain checked by the action before side effects.
	case ValueNumber, ValueBool, ValueNull, ValueMap, ValueSlice, ValueTyped:
		return SourceError(position, "%s.%s: expected a %s declaration reference as a string, got %s", atom.Name, field.Name, field.DeclarationKind, kindName(value.Kind))
	}
	return nil
}

func isDynamicDeclarationExpression(value string, bindings map[string]struct{}) bool {
	root, _, _ := strings.Cut(value, ".")
	if root == ExpressionInputName {
		return true
	}
	_, ok := bindings[root]
	return ok
}
