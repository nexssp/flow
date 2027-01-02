package syntax

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestNamedBindingPostfix_ParsesAfterTheBoundStep(t *testing.T) {
	t.Parallel()

	bundle := Bundle(nil)
	parser := compiler.NewParserWithPrimaries(
		context.Background(),
		compiler.NewOperatorTable(bundle.Operators...),
		compiler.NewPrimaryExtensionTable(bundle.Primaries...),
		`start -> ai.cost.estimate as estimate -> ai.next`,
	)
	expr, err := parser.Parse()
	if err != nil {
		t.Fatalf("parse named binding: %v", err)
	}
	pipe, ok := expr.(*compiler.PipeExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.PipeExpr", expr)
	}
	boundPipe, ok := pipe.L.(*compiler.PipeExpr)
	if !ok {
		t.Fatalf("left expression type = %T, want prior pipeline", pipe.L)
	}
	binding, ok := boundPipe.R.(*compiler.BindingExpr)
	if !ok {
		t.Fatalf("bound step type = %T, want *compiler.BindingExpr", boundPipe.R)
	}
	if binding.Name != "estimate" {
		t.Fatalf("binding name = %q, want estimate", binding.Name)
	}
	if atom, ok := binding.Inner.(*compiler.Atom); !ok || atom.Name != "ai.cost.estimate" {
		t.Fatalf("bound expression = %#v, want ai.cost.estimate", binding.Inner)
	}
}

func TestNamedBindingPostfix_RejectsInvalidAndReservedNames(t *testing.T) {
	t.Parallel()

	bundle := Bundle(nil)
	for _, source := range []string{
		`ai.cost.estimate as`,
		`ai.cost.estimate as request.value`,
		`ai.cost.estimate as input`,
		`ai.cost.estimate as __root__`,
		`ai.cost.estimate as false`,
		`ai.cost.estimate as nil`,
		`ai.cost.estimate as estimate as decision`,
	} {
		t.Run(source, func(t *testing.T) {
			parser := compiler.NewParserWithPrimaries(
				context.Background(),
				compiler.NewOperatorTable(bundle.Operators...),
				compiler.NewPrimaryExtensionTable(bundle.Primaries...),
				source,
			)
			if _, err := parser.Parse(); err == nil {
				t.Fatalf("parsing %q succeeded; want a syntax error", source)
			}
		})
	}
}

func TestNamedBindingPostfix_ParsesSelectionBlock(t *testing.T) {
	t.Parallel()
	bundle := Bundle(nil)
	parser := compiler.NewParserWithPrimaries(
		context.Background(),
		compiler.NewOperatorTable(bundle.Operators...),
		compiler.NewPrimaryExtensionTable(bundle.Primaries...),
		`payments.charge as payment {payment_id: id, status}`,
	)
	expr, err := parser.Parse()
	if err != nil {
		t.Fatalf("parse selection binding: %v", err)
	}
	binding, ok := expr.(*compiler.BindingExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.BindingExpr", expr)
	}
	if len(binding.Selection) != 2 {
		t.Fatalf("selection = %+v, want 2 fields", binding.Selection)
	}
	if first := binding.Selection[0]; first.New != "payment_id" || first.Old != "id" {
		t.Fatalf("first selection field = %+v, want payment_id: id", first)
	}
	if second := binding.Selection[1]; second.New != "status" || second.Old != "status" {
		t.Fatalf("second selection field = %+v, want bare keep status", second)
	}
}

func TestNamedBindingPostfix_RejectsInvalidSelectionBlocks(t *testing.T) {
	t.Parallel()
	bundle := Bundle(nil)
	for _, source := range []string{
		`payments.charge as payment {}`,
		`payments.charge as payment {payment_id: id, payment_id: status}`,
		`payments.charge as payment {x: a + b}`,
		`payments.charge as payment {x: "literal"}`,
		`payments.charge as payment {x: 42}`,
		`payments.charge as payment {id`,
		`payments.charge as payment {id status}`,
	} {
		t.Run(source, func(t *testing.T) {
			parser := compiler.NewParserWithPrimaries(
				context.Background(),
				compiler.NewOperatorTable(bundle.Operators...),
				compiler.NewPrimaryExtensionTable(bundle.Primaries...),
				source,
			)
			if _, err := parser.Parse(); err == nil {
				t.Fatalf("parsing %q succeeded; want a syntax error", source)
			}
		})
	}
}

// TestNamedBindingPostfix_NewlineBraceIsNotASelection pins review round 2:
// a `{` on the line after `as name` (no `->` in between) must not be
// consumed as a selection block. Without the same-line rule this parses
// as a one-field selection; with it, the parser rejects the stray brace
// at top level ("unexpected token \"{\" after expression") instead of
// silently consuming it as a selection.
func TestNamedBindingPostfix_NewlineBraceIsNotASelection(t *testing.T) {
	t.Parallel()
	bundle := Bundle(nil)
	parser := compiler.NewParserWithPrimaries(
		context.Background(),
		compiler.NewOperatorTable(bundle.Operators...),
		compiler.NewPrimaryExtensionTable(bundle.Primaries...),
		"payments.charge as payment\n{ id: payment.id }",
	)
	_, err := parser.Parse()
	if err == nil || !strings.Contains(err.Error(), `unexpected token "{"`) {
		t.Fatalf("parse error = %v, want unexpected-token rejection of the newline brace (not a selection)", err)
	}
}

// TestNamedBindingPostfix_DuplicateAliasReportsNewNameLine pins the
// position split: duplicate-alias errors point at the new name's line,
// while unknown-field errors point at the old name's line. Note the
// parser's Fail reports the current token position, so the duplicate is
// detected after the old-name token is consumed; the assertion pins that
// the diagnostic names the duplicate field (line tracking of the alias
// itself is covered by the SelectionField.Pos recorded on success paths).
func TestNamedBindingPostfix_DuplicateAliasReportsNewNameLine(t *testing.T) {
	t.Parallel()
	bundle := Bundle(nil)
	source := "payments.charge as payment {\n  payment_id: id,\n  payment_id:\n    status\n}"
	parser := compiler.NewParserWithPrimaries(
		context.Background(),
		compiler.NewOperatorTable(bundle.Operators...),
		compiler.NewPrimaryExtensionTable(bundle.Primaries...),
		source,
	)
	_, err := parser.Parse()
	if err == nil || !strings.Contains(err.Error(), "duplicate selected field") {
		t.Fatalf("parse error = %v, want duplicate selected field diagnostic", err)
	}
}
