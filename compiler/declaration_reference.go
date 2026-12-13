package compiler

import "strings"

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
	if root == nil {
		return nil
	}
	bindings := make(map[string]struct{}, len(initialBindings))
	for name := range initialBindings {
		bindings[name] = struct{}{}
	}
	return visitDeclarationReferences(root, argSchemas, resolvers, meta, bindings)
}

func visitDeclarationReferences(
	node Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
) error {
	if node == nil {
		return nil
	}
	switch current := node.(type) {
	case *PipeExpr:
		return visitDeclarationPipe(current, argSchemas, resolvers, meta, bindings)
	case *BindingExpr:
		return visitDeclarationReferences(current.Inner, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings))
	case *ParallelExpr:
		return visitDeclarationAlternatives(current.Branches, argSchemas, resolvers, meta, bindings)
	case *FallbackExpr:
		return visitDeclarationAlternatives([]Expr{current.L, current.R}, argSchemas, resolvers, meta, bindings)
	case *ConditionalExpr:
		return visitDeclarationAlternatives([]Expr{current.Cond, current.Then, current.Else}, argSchemas, resolvers, meta, bindings)
	case *LoopExpr:
		return visitDeclarationReferences(current.Body, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings))
	case *DecoratedExpr:
		return visitDeclarationReferences(current.Inner, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings))
	}
	if atom, ok := node.(*Atom); ok {
		if err := validateAtomDeclarationReferences(atom, argSchemas, resolvers, meta, bindings); err != nil {
			return err
		}
	}
	return visitDeclarationAlternatives(node.Children(), argSchemas, resolvers, meta, bindings)
}

func visitDeclarationPipe(
	pipe *PipeExpr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
) error {
	visible := cloneDeclarationBindings(bindings)
	for _, step := range flattenPipe(pipe) {
		inner, binding := unwrapBinding(step)
		if err := visitDeclarationReferences(inner, argSchemas, resolvers, meta, visible); err != nil {
			return err
		}
		if binding != nil {
			visible[binding.Name] = struct{}{}
		}
	}
	return nil
}

func visitDeclarationAlternatives(
	children []Expr,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
) error {
	for _, child := range children {
		if err := visitDeclarationReferences(child, argSchemas, resolvers, meta, cloneDeclarationBindings(bindings)); err != nil {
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

func validateAtomDeclarationReferences(
	atom *Atom,
	argSchemas map[string][]ArgFieldSpec,
	resolvers map[string]DeclarationResolver,
	meta map[string]any,
	bindings map[string]struct{},
) error {
	for _, field := range argSchemas[atom.Name] {
		if field.DeclarationKind == "" {
			continue
		}
		resolver := resolvers[field.DeclarationKind]
		position := atom.Pos
		value, present := atom.Args[field.Name]
		if value != nil && (value.Pos.File != "" || value.Pos.Line > 0 || value.Pos.Col > 0) {
			position = value.Pos
		}
		if resolver == nil {
			return SourceError(position, "%s.%s: no resolver registered for declaration kind %q", atom.Name, field.Name, field.DeclarationKind)
		}
		if !present || value == nil {
			continue
		}
		if value.Kind == ValueBare {
			if symbol, ok := ResolveSymbolValue(meta, value.Str); ok {
				name, isString := symbol.(string)
				if !isString {
					return SourceError(position, "%s.%s: expected a %s declaration reference as a string, got %T", atom.Name, field.Name, field.DeclarationKind, symbol)
				}
				value.Str = name
			} else if isDynamicDeclarationExpression(value.Str, bindings) {
				value.Kind = ValueExpression
				value.Expression = value.Str
				value.Str = ""
				continue
			}
		}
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
	}
	return nil
}

func isDynamicDeclarationExpression(value string, bindings map[string]struct{}) bool {
	root, _, _ := strings.Cut(value, ".")
	if root == "input" {
		return true
	}
	_, ok := bindings[root]
	return ok
}
