package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/runner"
)

func renderExplainASTWithContext(ctx context.Context, w io.Writer, cfg runner.Config, src, path string, jsonOut bool) error {
	topAST, pipelines, err := parseExplainASTWithContext(ctx, cfg, src, path)
	if err != nil {
		return err
	}

	if jsonOut {
		return writeExplainASTJSON(w, path, topAST, pipelines)
	}
	renderExplainASTText(w, path, topAST, pipelines)
	return nil
}

func parseExplainASTWithContext(
	ctx context.Context, cfg runner.Config, src, path string,
) (topAST compiler.Expr, pipelines map[string]compiler.Expr, err error) {
	clean, meta, err := compiler.Preprocess(ctx, cfg.Directives, src, path)
	if err != nil {
		return nil, nil, fmt.Errorf("preprocess: %w", err)
	}

	if strings.TrimSpace(clean) != "" {
		ast, parseErr := compiler.NewParserWithFileOffset(
			ctx, cfg.Operators, cfg.PrimariesFor(meta), clean, path, 0,
		).Parse()
		if parseErr != nil {
			return nil, nil, fmt.Errorf("parse: %w", parseErr)
		}
		topAST = ast
	}

	rawPipelines, _ := meta["pipelines"].(map[string]string)
	topContribs := compiler.PreprocessContributionsFromMeta(meta, cfg.CompileOpts...)

	pipelines = make(map[string]compiler.Expr, len(rawPipelines))
	for name, body := range rawPipelines {
		fragClean, fragMeta, perr := compiler.Preprocess(ctx, cfg.Directives, body, name)
		if perr != nil {
			return nil, nil, fmt.Errorf("@pipeline %s: preprocess: %w", name, perr)
		}
		if strings.TrimSpace(fragClean) == "" {
			continue
		}
		fragPrimaries := cfg.PrimariesFor(fragMeta, topContribs.Primaries...)
		ast, parseErr := compiler.NewParserWithFileOffset(
			ctx, cfg.Operators, fragPrimaries, fragClean, name, 0,
		).Parse()
		if parseErr != nil {
			return nil, nil, fmt.Errorf("@pipeline %s: %w", name, parseErr)
		}
		pipelines[name] = ast
	}

	return topAST, pipelines, nil
}

func renderExplainASTText(w io.Writer, path string, topAST compiler.Expr, pipelines map[string]compiler.Expr) {
	useColor := colorEnabled(w)

	fmt.Fprintf(w, "%s\n\n", bold(path, useColor))

	if topAST != nil {
		fmt.Fprintf(w, "  %s\n", dim("[top-level]", useColor))
		renderASTNode(w, topAST, "  ", useColor)
		fmt.Fprintln(w)
	}

	names := make([]string, 0, len(pipelines))
	for name := range pipelines {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		fmt.Fprintf(w, "  @pipeline %s  %s\n",
			name, dim("[definition]", useColor))
		renderASTNode(w, pipelines[name], "  ", useColor)
		fmt.Fprintln(w)
	}
}

func renderASTNode(w io.Writer, expr compiler.Expr, indent string, useColor bool) {
	if expr == nil {
		fmt.Fprintf(w, "%s%s\n", indent, dim("(nil)", useColor))
		return
	}

	switch n := expr.(type) {
	case *compiler.Atom:
		fmt.Fprintf(w, "%s%-12s %s%s\n",
			indent,
			cyan("Atom", useColor),
			cyan(n.Name, useColor),
			formatASTArgs(n.Args, n.ArgSpreads, useColor),
		)

	case *compiler.LiteralExpr:
		fmt.Fprintf(w, "%s%-12s %v\n",
			indent,
			cyan("Literal", useColor),
			n.Val,
		)

	case *compiler.ValueExpr:
		fmt.Fprintf(w, "%s%-12s %s\n",
			indent,
			cyan("Value", useColor),
			formatASTValue(n.Value),
		)

	case *compiler.PipeExpr:
		fmt.Fprintf(w, "%s%s\n", indent, dim("Pipe ->", useColor))
		renderASTNode(w, n.L, indent+"  ", useColor)
		renderASTNode(w, n.R, indent+"  ", useColor)

	case *compiler.ParallelExpr:
		fmt.Fprintf(w, "%s%s\n", indent, dim("Parallel &", useColor))
		for _, b := range n.Branches {
			renderASTNode(w, b, indent+"  ", useColor)
		}

	case *compiler.FallbackExpr:
		fmt.Fprintf(w, "%s%s\n", indent, dim("Fallback ||", useColor))
		renderASTNode(w, n.L, indent+"  ", useColor)
		renderASTNode(w, n.R, indent+"  ", useColor)

	case *compiler.ConditionalExpr:
		fmt.Fprintf(w, "%s%s\n", indent, dim("Conditional ?:", useColor))
		fmt.Fprintf(w, "%s  %s\n", indent, dim("Cond:", useColor))
		renderASTNode(w, n.Cond, indent+"    ", useColor)
		fmt.Fprintf(w, "%s  %s\n", indent, dim("Then:", useColor))
		renderASTNode(w, n.Then, indent+"    ", useColor)
		if n.Else != nil {
			fmt.Fprintf(w, "%s  %s\n", indent, dim("Else:", useColor))
			renderASTNode(w, n.Else, indent+"    ", useColor)
		}

	case *compiler.ProjectionExpr:
		raw := strings.TrimSpace(n.Raw)
		if len(raw) > 60 {
			raw = raw[:57] + "..."
		}
		fmt.Fprintf(w, "%s%-12s %s\n",
			indent,
			cyan("Projection", useColor),
			dim("{ "+raw+" }", useColor),
		)

	case *compiler.LoopExpr:
		fmt.Fprintf(w, "%s%-12s %s\n",
			indent,
			cyan("Loop", useColor),
			dim("until("+n.Until+")", useColor),
		)
		renderASTNode(w, n.Body, indent+"  ", useColor)

	case *compiler.AssertExpr:
		msg := ""
		if n.MessageExpression != "" {
			msg = " " + dim("message expression: "+n.MessageExpression, useColor)
		} else if n.Message != "" {
			msg = " " + dim(`"`+n.Message+`"`, useColor)
		}
		fmt.Fprintf(w, "%s%-12s %s%s\n",
			indent,
			cyan("Assert", useColor),
			dim(n.Condition, useColor),
			msg,
		)

	default:
		fmt.Fprintf(w, "%s%s\n", indent,
			dim(fmt.Sprintf("Unknown(%T)", expr), useColor))
	}
}

func formatASTArgs(args map[string]*compiler.Value, spreads []*compiler.Value, useColor bool) string {
	if len(args) == 0 && len(spreads) == 0 {
		return ""
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("  (")
	first := true
	for _, spread := range spreads {
		if !first {
			b.WriteString(",")
		}
		b.WriteString(" ... ")
		b.WriteString(formatASTValue(spread))
		first = false
	}
	for i, k := range keys {
		if !first || i > 0 {
			b.WriteString(",")
		}
		b.WriteString(" ")
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(formatASTValue(args[k]))
		first = false
	}
	b.WriteString(" )")
	return dim(b.String(), useColor)
}

func formatASTValue(v *compiler.Value) string {
	if v == nil {
		return "nil"
	}
	switch v.Kind {
	case compiler.ValueString:
		return fmt.Sprintf("%q", v.Str)
	case compiler.ValueBare:
		return v.Str
	case compiler.ValueNumber:
		return fmt.Sprintf("%g", v.Num)
	case compiler.ValueBool:
		return strconv.FormatBool(v.Bool)
	case compiler.ValueNull:
		return "null"
	case compiler.ValueRef:
		if v.Ref == "" {
			return "."
		}
		return "." + v.Ref
	case compiler.ValueMap:
		return "{...}"
	case compiler.ValueSlice:
		return "[...]"
	case compiler.ValueTyped:
		return fmt.Sprintf("<typed %T>", v.Typed)
	case compiler.ValueExpression:
		return "expr(" + v.Expression + ")"
	}
	return "?"
}

type ASTPosition struct {
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	Col  int    `json:"col,omitempty"`
}

type ASTNode struct {
	Kind string       `json:"kind"`
	Pos  *ASTPosition `json:"pos,omitempty"`

	Name    string         `json:"name,omitempty"`
	Args    map[string]any `json:"args,omitempty"`
	Spreads []any          `json:"spreads,omitempty"`

	Raw               string `json:"raw,omitempty"`
	Condition         string `json:"condition,omitempty"`
	Message           string `json:"message,omitempty"`
	MessageExpression string `json:"message_expression,omitempty"`
	Until             string `json:"until,omitempty"`

	L        *ASTNode   `json:"l,omitempty"`
	R        *ASTNode   `json:"r,omitempty"`
	Cond     *ASTNode   `json:"cond,omitempty"`
	Then     *ASTNode   `json:"then,omitempty"`
	Else     *ASTNode   `json:"else,omitempty"`
	Body     *ASTNode   `json:"body,omitempty"`
	Branches []*ASTNode `json:"branches,omitempty"`
}

type ASTPipeline struct {
	Name string   `json:"name"`
	Body *ASTNode `json:"body"`
}

type ASTReport struct {
	Path      string        `json:"path"`
	TopLevel  *ASTNode      `json:"top_level,omitempty"`
	Pipelines []ASTPipeline `json:"pipelines,omitempty"`
}

func writeExplainASTJSON(
	w io.Writer, path string, topAST compiler.Expr, pipelines map[string]compiler.Expr,
) error {
	report := ASTReport{
		Path:     path,
		TopLevel: astNodeOf(topAST),
	}

	names := make([]string, 0, len(pipelines))
	for name := range pipelines {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		report.Pipelines = append(report.Pipelines, ASTPipeline{
			Name: name,
			Body: astNodeOf(pipelines[name]),
		})
	}

	return writeJSON(w, report, true)
}

func astNodeOf(expr compiler.Expr) *ASTNode {
	if expr == nil {
		return nil
	}
	node := buildASTNode(expr)
	if p := resolveExprPos(expr); p != (compiler.Position{}) {
		node.Pos = &ASTPosition{File: p.File, Line: p.Line, Col: p.Col}
	}
	return node
}

func buildASTNode(expr compiler.Expr) *ASTNode {
	switch n := expr.(type) {
	case *compiler.Atom:
		var args map[string]any
		if len(n.Args) > 0 {
			args = make(map[string]any, len(n.Args))
			for k, v := range n.Args {
				args[k] = valueToAny(v)
			}
		}
		var spreads []any
		if len(n.ArgSpreads) > 0 {
			spreads = make([]any, len(n.ArgSpreads))
			for i, spread := range n.ArgSpreads {
				spreads[i] = valueToAny(spread)
			}
		}
		return &ASTNode{Kind: "Atom", Name: n.Name, Args: args, Spreads: spreads}

	case *compiler.LiteralExpr:
		return &ASTNode{Kind: "Literal", Name: fmt.Sprintf("%v", n.Val)}

	case *compiler.ValueExpr:
		return &ASTNode{Kind: "Value", Name: formatASTValue(n.Value)}

	case *compiler.PipeExpr:
		return &ASTNode{Kind: "Pipe", L: astNodeOf(n.L), R: astNodeOf(n.R)}

	case *compiler.ParallelExpr:
		branches := make([]*ASTNode, len(n.Branches))
		for i, b := range n.Branches {
			branches[i] = astNodeOf(b)
		}
		return &ASTNode{Kind: "Parallel", Branches: branches}

	case *compiler.FallbackExpr:
		return &ASTNode{Kind: "Fallback", L: astNodeOf(n.L), R: astNodeOf(n.R)}

	case *compiler.ConditionalExpr:
		return &ASTNode{
			Kind: "Conditional",
			Cond: astNodeOf(n.Cond),
			Then: astNodeOf(n.Then),
			Else: astNodeOf(n.Else),
		}

	case *compiler.ProjectionExpr:
		return &ASTNode{Kind: "Projection", Raw: n.Raw}

	case *compiler.LoopExpr:
		return &ASTNode{Kind: "Loop", Body: astNodeOf(n.Body), Until: n.Until}

	case *compiler.AssertExpr:
		return &ASTNode{
			Kind:              "Assert",
			Condition:         n.Condition,
			Message:           n.Message,
			MessageExpression: n.MessageExpression,
		}
	}
	return &ASTNode{Kind: fmt.Sprintf("Unknown(%T)", expr)}
}

// resolveExprPos returns the source position to attribute to expr: its
// own stored position when set, otherwise the first non-zero position
// recovered from the specific children the original traversal
// considered. Returns the zero Position for a nil expression or when
// nothing in the considered subtree carries a position.
//
// The traversal order is load-bearing for diagnostics and is pinned by
// resolveExprPos tests: PipeExpr and LoopExpr only descend into their
// left / body arm respectively, FallbackExpr tries L then R,
// ConditionalExpr tries Cond then Then then Else, ParallelExpr tries
// each branch in order, and DecoratedExpr contributes no position (it
// was never part of the original traversal).
func resolveExprPos(e compiler.Expr) compiler.Position {
	if e == nil {
		return compiler.Position{}
	}
	if p, ok := leafPos(e); ok {
		return p
	}
	if p, ok := compositePos(e); ok {
		return p
	}
	return compiler.Position{}
}

// leafPos handles the expression kinds that carry their own position
// directly and unconditionally — a zero position is still returned as
// the node's own, not as "not found". Every other expression kind
// returns false so resolveExprPos falls through to compositePos.
func leafPos(e compiler.Expr) (compiler.Position, bool) {
	switch n := e.(type) {
	case *compiler.Atom:
		return n.Pos, true
	case *compiler.LiteralExpr:
		return n.Pos, true
	case *compiler.ValueExpr:
		return n.Pos, true
	case *compiler.ProjectionExpr:
		return n.Pos, true
	case *compiler.AssertExpr:
		return n.Pos, true
	default:
		return compiler.Position{}, false
	}
}

// compositePos handles expression kinds whose position may be stored
// locally or recovered from a specific subset of children. The subset
// for each kind matches the original single-function switch; changing
// it would change which errors are attributed to which line.
func compositePos(e compiler.Expr) (compiler.Position, bool) {
	switch n := e.(type) {
	case *compiler.LoopExpr:
		return ownOrChild(n.Pos, n.Body)
	case *compiler.PipeExpr:
		return ownOrChild(n.Pos, n.L)
	case *compiler.FallbackExpr:
		return ownOrChild(n.Pos, n.L, n.R)
	case *compiler.ConditionalExpr:
		return ownOrChild(n.Pos, n.Cond, n.Then, n.Else)
	case *compiler.ParallelExpr:
		return ownOrChild(n.Pos, n.Branches...)
	default:
		return compiler.Position{}, false
	}
}

// ownOrChild returns pos when it is set, otherwise the first non-zero
// position found by walking children in the given order. The variadic
// signature lets compositePos express each kind's traversal directly;
// nil children (ConditionalExpr.Else can be nil) are skipped by
// resolveExprPos.
func ownOrChild(pos compiler.Position, children ...compiler.Expr) (compiler.Position, bool) {
	if pos != (compiler.Position{}) {
		return pos, true
	}
	for _, c := range children {
		if p := resolveExprPos(c); p != (compiler.Position{}) {
			return p, true
		}
	}
	return compiler.Position{}, false
}

func valueToAny(v *compiler.Value) any {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case compiler.ValueString:
		return v.Str
	case compiler.ValueBare:
		return v.Str
	case compiler.ValueNumber:
		return v.Num
	case compiler.ValueBool:
		return v.Bool
	case compiler.ValueNull:
		return nil
	case compiler.ValueRef:
		if v.Ref == "" {
			return "."
		}
		return "." + v.Ref
	case compiler.ValueMap:
		m := make(map[string]any, len(v.Map)+len(v.Spreads))
		for index, spread := range v.Spreads {
			m[fmt.Sprintf("...%d", index+1)] = valueToAny(spread)
		}
		for _, e := range v.Map {
			m[e.Key] = valueToAny(e.Value)
		}
		return m
	case compiler.ValueSlice:
		s := make([]any, len(v.Slice))
		for i, e := range v.Slice {
			s[i] = valueToAny(e)
		}
		return s
	case compiler.ValueTyped:
		return fmt.Sprintf("<typed %T>", v.Typed)
	case compiler.ValueExpression:
		return map[string]any{"$expression": v.Expression}
	}
	return nil
}
