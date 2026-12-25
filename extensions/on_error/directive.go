package on_error

import (
	"context"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/func"
)

type Rule struct {
	Condition string
	Target    string
	Position  compiler.Position
}

type Config struct {
	Rules      []Rule
	ElseTarget string
}

var Directive = compiler.Directive{
	Name: "on_error",
	Example: `@on_error {
  when error.kind == "Timeout" -> cov.recoverable
  else -> runtime.noop
}`,
	Handler:     handleDirective,
	OpaqueBlock: true,
}

func handleDirective(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	pos := compiler.Position{File: req.File, Line: req.I + 1}
	line := strings.TrimSpace(req.Lines[req.I])

	// NEW: short form — `@on_error target` or `@on_error:target`.
	//
	// When the rest of the declaration line does not begin with `{`,
	// treat it as a bare target action name and record it as the sole
	// (catch-all) recovery. This is exactly equivalent to
	//
	//     @on_error {
	//       else -> target
	//     }
	//
	// The target is resolved at runtime through the action resolver,
	// so it may name a pipeline (`pipeline.recover`), a bundled action
	// (`error.passthrough`), or any other registered capability.
	rest := strings.TrimSpace(strings.TrimPrefix(line, "@on_error"))
	rest = strings.TrimPrefix(rest, ":")
	rest = strings.TrimSpace(rest)

	if !strings.HasPrefix(rest, "{") {
		target := strings.TrimSpace(compiler.StripExprComments(rest))
		if target == "" {
			return compiler.DirectiveRes{}, compiler.SourceError(pos,
				"@on_error: expected `{ ... }` block or a target action name")
		}
		req.Out["on_error"] = Config{ElseTarget: target}
		return compiler.DirectiveRes{Next: req.I + 1}, nil
	}

	// Long form: retain parser-provided spans so generated-build diagnostics can
	// identify an unsupported rule, including comma-separated inline entries.
	block, err := req.ReadBlockWithSpans(req.I)
	if err != nil {
		return compiler.DirectiveRes{}, compiler.SourceError(pos, "@on_error: %v", err)
	}

	cfg := Config{}
	for _, entry := range block.Entries {
		line := entry.Text
		if line == "" {
			continue
		}
		entryPos := req.PositionAt(entry.Span.Start)

		if line == "else" || strings.HasPrefix(line, "else ") || strings.HasPrefix(line, "else\t") || strings.HasPrefix(line, "else->") {
			_, target, ok := strings.Cut(line, "->")
			if !ok {
				return compiler.DirectiveRes{}, compiler.SourceError(entryPos, "invalid else clause: %q", line)
			}
			cfg.ElseTarget = strings.TrimSpace(compiler.StripExprComments(target))
			continue
		}

		if after, ok := strings.CutPrefix(line, "when"); ok && after != "" && (after[0] == ' ' || after[0] == '\t') {
			rest := strings.TrimSpace(after)
			condition, target, ok := strings.Cut(rest, "->")
			if !ok {
				return compiler.DirectiveRes{}, compiler.SourceError(entryPos, "invalid when clause: %q", line)
			}
			condition = strings.TrimSpace(compiler.StripExprComments(condition))
			target = strings.TrimSpace(compiler.StripExprComments(target))
			if _, err := compiler.CompileRuntimeExpression(condition, entryPos, funcs.ExpressionCompilerFromMeta(req.Out)); err != nil {
				return compiler.DirectiveRes{}, compiler.SourceError(entryPos, "@on_error: invalid when condition: %v", err)
			}
			cfg.Rules = append(cfg.Rules, Rule{Condition: condition, Target: target, Position: entryPos})
			continue
		}

		return compiler.DirectiveRes{}, compiler.SourceError(entryPos,
			"expected 'when <cond> -> <target>' or 'else -> <target>', got %q", line)
	}

	req.Out["on_error"] = cfg
	return compiler.DirectiveRes{Next: block.Next}, nil
}
