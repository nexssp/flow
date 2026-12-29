package syntax

import (
	"context"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

const letKeywordName = "let"

type letKeyword struct{}

func (letKeyword) Name() string    { return letKeywordName }
func (letKeyword) Keyword() string { return letKeywordName }

// Parse implements `let name = expression` as a pipeline step that binds a
// lexical value without replacing the current payload.
func (letKeyword) Parse(p *compiler.Parser) (compiler.Expr, error) {
	position := p.Position()
	p.Advance() // consume `let`

	name, err := parseLetBinding(p)
	if err != nil {
		return nil, err
	}
	value, valuePosition, err := parseLetValue(p)
	if err != nil {
		return nil, err
	}
	return &LetExpr{Name: name, Value: value, ValuePos: valuePosition, Pos: position}, nil
}

func parseLetBinding(p *compiler.Parser) (string, error) {
	if p.Current().Type != compiler.TokIdent {
		return "", p.Fail(p.Current().Line, "let: expected a binding name after let")
	}
	name := p.Current().Lit
	namePosition := p.Position()
	if err := compiler.ValidateExpressionBindingName(name); err != nil {
		return "", compiler.SourceError(namePosition, "let: %v", err)
	}
	p.Advance()

	if p.Current().Type != compiler.TokEquals {
		return "", p.Fail(p.Current().Line, "let: expected '=' after binding name %q", name)
	}
	p.Advance()
	return name, nil
}

type letDelimiterDepth struct {
	parens   int
	brackets int
	braces   int
}

func (depth *letDelimiterDepth) isTopLevel() bool {
	return depth.parens == 0 && depth.brackets == 0 && depth.braces == 0
}

func (depth *letDelimiterDepth) consume(tokenType compiler.TokenType) {
	switch {
	case tokenType == compiler.TokLParen:
		depth.parens++
	case tokenType == compiler.TokRParen && depth.parens > 0:
		depth.parens--
	case tokenType == compiler.TokLBracket:
		depth.brackets++
	case tokenType == compiler.TokRBracket && depth.brackets > 0:
		depth.brackets--
	case tokenType == compiler.TokLBrace:
		depth.braces++
	case tokenType == compiler.TokRBrace && depth.braces > 0:
		depth.braces--
	}
}

//nolint:gocritic // Positional returns keep this parser helper concise.
func parseLetValue(p *compiler.Parser) (string, compiler.Position, error) {
	if p.Current().Type == compiler.TokEOF || p.Current().Type == compiler.TokArrow {
		return "", compiler.Position{}, p.Fail(p.Current().Line, "let: expected an expression after '='")
	}
	valuePosition := p.Position()
	valueStart := p.Current().Offset
	var depth letDelimiterDepth
	for {
		token := p.Current()
		if token.Type == compiler.TokEOF || (depth.isTopLevel() &&
			(token.Type == compiler.TokArrow || token.Type == compiler.TokRBrace)) {
			break
		}
		depth.consume(token.Type)
		p.Advance()
	}
	value := strings.TrimSpace(p.Src()[valueStart:p.Current().Offset])
	if value == "" {
		return "", compiler.Position{}, p.Fail(valuePosition.Line, "let: expected an expression after '='")
	}
	return value, valuePosition, nil
}

// LetExpr evaluates Value against the current input, binds the result to Name
// in the pipeline's lexical expression scope, and passes the input through
// unchanged.
type LetExpr struct {
	Name     string
	Value    string
	ValuePos compiler.Position
	Pos      compiler.Position
}

func (*LetExpr) Node()                         {}
func (e *LetExpr) Position() compiler.Position { return e.Pos }
func (*LetExpr) Children() []compiler.Expr     { return nil }

func (e *LetExpr) RewriteCompileTimeExpressions(rewrite func(string, compiler.Position) (string, error)) error {
	value, err := rewrite(e.Value, e.ValuePos)
	if err != nil {
		return err
	}
	e.Value = value
	return nil
}

func (*LetExpr) Analyze(compiler.CapabilityResolver) error { return nil }

func (e *LetExpr) AnalyzeTypes(ctx compiler.TypeAnalysisContext) (compiler.TypeDescriptor, error) {
	output, _, _, err := e.AnalyzeTypesWithBinding(ctx)
	return output, err
}

func (e *LetExpr) AnalyzeTypesWithBinding(ctx compiler.TypeAnalysisContext) (output compiler.TypeDescriptor, bindingName string, bindingType compiler.TypeDescriptor, err error) {
	if validationErr := compiler.ValidateExpressionBindingName(e.Name); validationErr != nil {
		err = compiler.SourceError(e.Pos, "let: %v", validationErr)
		return
	}
	if ctx.CheckExpression != nil {
		bindingType, err = ctx.CheckExpression(compiler.StripExprComments(e.Value), ctx, e.ValuePos)
		if err != nil {
			return
		}
	}
	if ctx.Bindings != nil {
		ctx.Bindings[e.Name] = bindingType
	}
	if ctx.PipelineBindings != nil {
		ctx.PipelineBindings[e.Name] = struct{}{}
	}
	output = ctx.Input
	bindingName = e.Name
	return
}

func (e *LetExpr) DescribeActionGraph() compiler.ActionGraphDescription {
	return compiler.ActionGraphDescription{Kind: letKeywordName, Name: "let.evaluate"}
}

func (e *LetExpr) Build(_ context.Context, bCtx *compiler.BuildContext) (action.AnyAction, error) {
	if err := compiler.ValidateExpressionBindingName(e.Name); err != nil {
		return nil, compiler.SourceError(e.Pos, "let: %v", err)
	}
	program, err := bCtx.CompileExpression(compiler.StripExprComments(e.Value), e.ValuePos)
	if err != nil {
		return nil, err
	}
	return action.New("let.evaluate", func(execCtx context.Context, input any) (any, error) {
		if !compiler.HasExpressionScope(execCtx) {
			execCtx = compiler.WithExpressionScope(execCtx, input)
		}
		value, evalErr := program.Evaluate(execCtx, input)
		if evalErr != nil {
			return nil, xerr.Validation(fmt.Sprintf("let: cannot evaluate binding %q", e.Name), evalErr)
		}
		if bindErr := compiler.BindExpressionValue(execCtx, e.Name, value); bindErr != nil {
			return nil, xerr.Validation("let: " + bindErr.Error())
		}
		return input, nil
	}).Tag("control", "let").Build(), nil
}
