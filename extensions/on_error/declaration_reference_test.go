package on_error

import (
	"testing"

	"github.com/nexssp/flow/compiler"
)

var _ compiler.DeclarationReferenceChildProvider = (*ErrorGuardExpr)(nil)

func TestDeclarationReferenceChildrenSeparateProtectedAndRecoveryInputs(t *testing.T) {
	t.Parallel()

	protected := &compiler.LiteralExpr{Val: "protected"}
	recovery := &compiler.LiteralExpr{Val: "recovery"}
	inputFields := map[string]*compiler.Value{
		"schema": {Kind: compiler.ValueString, Str: "Inherited"},
	}
	guard := &ErrorGuardExpr{
		Protected: protected,
		Cases:     []ErrorGuardCase{{IsElse: true, Body: recovery}},
	}

	children := guard.DeclarationReferenceChildren(inputFields)
	if len(children) != 2 {
		t.Fatalf("declaration-reference child count = %d, want 2", len(children))
	}
	if children[0].Expr != protected || children[0].InputFields["schema"] != inputFields["schema"] {
		t.Fatalf("protected child context = %#v, want inherited input fields", children[0])
	}
	if children[1].Expr != recovery || children[1].InputFields != nil {
		t.Fatalf("recovery child context = %#v, want no inherited input fields", children[1])
	}
}
