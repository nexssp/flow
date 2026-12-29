package loop

import (
	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/internal/exprsyntax"
)

// loopKeyword is the compile-time parser extension. It has no runtime
// state; every expansion produces a fresh compiler.LoopExpr.
type loopKeyword struct{}

func (loopKeyword) Name() string    { return "loop" }
func (loopKeyword) Keyword() string { return "loop" }

func (loopKeyword) Parse(p *compiler.Parser) (compiler.Expr, error) {
	startPos := p.Position()
	p.Advance() // consume 'loop'
	if p.Current().Type != compiler.TokLParen {
		return nil, p.Fail(p.Current().Line, "expected '(' after loop")
	}
	p.Advance()

	body, err := p.ParseExpr(0)
	if err != nil {
		return nil, err
	}
	if p.Current().Type != compiler.TokRParen {
		return nil, p.Fail(p.Current().Line, "expected ')' after loop body")
	}
	p.Advance()

	if p.Current().Type != compiler.TokIdent || p.Current().Lit != "until" {
		return nil, p.Fail(p.Current().Line, "expected 'until' after loop body")
	}
	p.Advance()

	if p.Current().Type != compiler.TokLParen {
		return nil, p.Fail(p.Current().Line, "expected '(' after until")
	}
	p.Advance()

	// Scan the raw text between the outer parens; it is compiled later by
	// the runtime with expr-lang, not here.
	rawCondition, err := exprsyntax.ScanParenthesized(p, "'until(...)' condition")
	if err != nil {
		return nil, err
	}

	return &compiler.LoopExpr{Body: body, Until: rawCondition, Pos: startPos}, nil
}
