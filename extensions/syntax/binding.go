package syntax

import (
	"github.com/nexssp/flow/compiler"
)

const bindingKeyword = "as"

type namedBindingPostfix struct{}

func (namedBindingPostfix) Name() string                     { return "named_binding" }
func (namedBindingPostfix) PostfixToken() compiler.TokenType { return compiler.TokIdent }
func (namedBindingPostfix) MatchesPostfix(p *compiler.Parser) bool {
	return p.Current().Type == compiler.TokIdent && p.Current().Lit == bindingKeyword
}

func (namedBindingPostfix) Parse(p *compiler.Parser) (compiler.Expr, error) {
	return nil, p.Fail(p.Current().Line, "`as name` is a postfix binding, not a primary")
}

func (namedBindingPostfix) ParsePostfix(p *compiler.Parser, left compiler.Expr) (compiler.Expr, error) {
	position := p.Position()
	p.Advance() // consume `as`
	if p.Current().Type != compiler.TokIdent {
		return nil, p.Fail(p.Current().Line, "expected a binding name after `as`")
	}
	if _, alreadyBound := left.(*compiler.BindingExpr); alreadyBound {
		return nil, p.Fail(position.Line, "a pipeline step may have only one `as` binding")
	}
	name := p.Current().Lit
	nameLine := p.Current().Line
	if err := compiler.ValidateExpressionBindingName(name); err != nil {
		return nil, p.Fail(p.Current().Line, "%v", err)
	}
	p.Advance()
	selection, err := parseBindingSelection(p, nameLine)
	if err != nil {
		return nil, err
	}
	return &compiler.BindingExpr{Inner: left, Name: name, Selection: selection, Pos: position}, nil
}

// parseBindingSelection parses the optional `{new: old, keep}` block after
// `as name`. Only top-level field names are allowed — no expressions, no
// nesting; assembly stays in projections. The `{` must start on the same
// line as the binding name: the lexer has no newline tokens, so without
// this rule a following line's projection would be misread as a selection
// block. Returns nil when no block follows.
func parseBindingSelection(p *compiler.Parser, nameLine int) ([]compiler.SelectionField, error) {
	if p.Current().Type != compiler.TokLBrace || p.Current().Line != nameLine {
		return nil, nil
	}
	openLine := p.Current().Line
	p.Advance() // consume `{`
	var selection []compiler.SelectionField
	seen := make(map[string]struct{})
	for {
		token := p.Current()
		if token.Type == compiler.TokRBrace {
			p.Advance()
			break
		}
		if token.Type == compiler.TokEOF {
			return nil, p.Fail(openLine, "unterminated selection block in `as name { ... }`: missing '}'")
		}
		if token.Type != compiler.TokIdent {
			return nil, p.Fail(token.Line, "selection block allows only top-level field names (`new: old` or bare `keep`); expressions belong in projections")
		}
		fieldPos := p.Position()
		newName := token.Lit
		newPos := fieldPos
		p.Advance()
		oldName := newName
		if p.Current().Type == compiler.TokColon {
			p.Advance() // consume `:`
			if p.Current().Type != compiler.TokIdent {
				return nil, p.Fail(p.Current().Line, "expected a field name after ':' in selection block; expressions belong in projections")
			}
			// Point diagnostics at the old (producer) field name, not the
			// new alias, so multiline blocks locate the failing field.
			fieldPos = p.Position()
			oldName = p.Current().Lit
			p.Advance()
		}
		if _, duplicate := seen[newName]; duplicate {
			return nil, p.Fail(newPos.Line, "duplicate selected field %q in selection block", newName)
		}
		seen[newName] = struct{}{}
		selection = append(selection, compiler.SelectionField{New: newName, Old: oldName, Pos: fieldPos})
		if p.Current().Type == compiler.TokComma {
			p.Advance()
		} else if p.Current().Type != compiler.TokRBrace {
			return nil, p.Fail(p.Current().Line, "expected ',' or '}' in selection block")
		}
	}
	if len(selection) == 0 {
		return nil, p.Fail(openLine, "empty selection block in `as name { ... }`: select at least one field")
	}
	return selection, nil
}
