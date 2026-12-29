package exprsyntax

import (
	"strings"

	compiler "github.com/nexssp/flow/compiler"
)

// IsExpressionPunctuation reports whether lit is one ASCII punctuation rune
// used by expr-lang but not tokenized by the Flow lexer.
func IsExpressionPunctuation(lit string) bool {
	if len(lit) != 1 {
		return false
	}
	return strings.ContainsRune("[];+-*/%^<>", rune(lit[0]))
}

// ScanParenthesized reads source tokens inside an already-opened '(' until the
// matching ')' and consumes the closing delimiter.
func ScanParenthesized(p *compiler.Parser, label string) (string, error) {
	start := p.Current().Offset
	depth := 1
scan:
	for p.Current().Type != compiler.TokEOF {
		switch p.Current().Type {
		case compiler.TokLParen:
			depth++
		case compiler.TokRParen:
			depth--
			if depth == 0 {
				break scan
			}
		case compiler.TokInvalid:
			if !IsExpressionPunctuation(p.Current().Lit) {
				return "", p.Fail(p.Current().Line, "unexpected character %q", p.Current().Lit)
			}
		case compiler.TokEOF, compiler.TokIdent, compiler.TokString, compiler.TokNumber,
			compiler.TokArrow, compiler.TokPipe, compiler.TokAmpersand, compiler.TokOrOr,
			compiler.TokLBrace, compiler.TokRBrace, compiler.TokLBracket, compiler.TokRBracket,
			compiler.TokColon, compiler.TokEquals,
			compiler.TokComma, compiler.TokQuestion, compiler.TokHash, compiler.TokTilde,
			compiler.TokAtBrace, compiler.TokAtPrompt:
		}
		p.Advance()
	}
	if p.Current().Type != compiler.TokRParen {
		return "", p.Fail(p.Current().Line, "unclosed %s", label)
	}
	raw := strings.TrimSpace(p.Src()[start:p.Current().Offset])
	p.Advance()
	return raw, nil
}
