package projection

import (
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"
)

// expressionReferencedIdentifiers returns the lexical roots read by a compiled
// projection. Filtering projection environment normalization by this set keeps
// unreferenced symbol namespaces (notably @embed byte maps) out of the view.
func expressionReferencedIdentifiers(program *vm.Program) map[string]struct{} {
	if program == nil || program.Node() == nil {
		return nil
	}
	identifiers := referencedIdentifiersFromNode(program.Node())
	if _, usesWholeEnvironment := identifiers["$env"]; usesWholeEnvironment {
		// $env can read arbitrary environment entries, so its dependency set is
		// not statically knowable. Disable view filtering for this expression.
		return nil
	}
	return identifiers
}

func referencedIdentifiersFromNode(node ast.Node) map[string]struct{} {
	visitor := referencedIdentifierVisitor{}
	ast.Walk(&node, visitor)
	return visitor
}

type referencedIdentifierVisitor map[string]struct{}

//nolint:gocritic // ast.Visitor requires a pointer to the interface value.
func (visitor referencedIdentifierVisitor) Visit(node *ast.Node) {
	switch current := (*node).(type) {
	case *ast.IdentifierNode:
		identifier := current
		visitor[identifier.Value] = struct{}{}
	case *ast.BuiltinNode:
		// expr's generic AST walker omits BuiltinNode.Map, which holds the
		// optimized body of fused filter/map chains.
		if current.Map != nil {
			mapped := current.Map
			ast.Walk(&mapped, visitor)
		}
	}
}
