package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/terminal"
)

const (
	assertRed   = "\x1b[31m"
	assertGreen = "\x1b[32m"
	assertReset = "\x1b[0m"

	assertionPhaseRuntime = "runtime"
	assertionPhaseSyntax  = "syntax"
)

// GeneratedAssertionsMetadataKey carries build-time lowered @assert checks.
const GeneratedAssertionsMetadataKey = "generated.assertions"

// GeneratedAssertion is one build-time lowered @assert expression.
type GeneratedAssertion struct {
	Source            string
	Position          compiler.Position
	ReferencesActions bool
	Evaluate          func(map[string]any) (any, error)
}

// GeneratedAssertionsFromMeta returns the lowered assertions embedded in a
// generated program's metadata.
func GeneratedAssertionsFromMeta(meta map[string]any) []GeneratedAssertion {
	assertions, _ := meta[GeneratedAssertionsMetadataKey].([]GeneratedAssertion)
	return assertions
}

func paintAssert(s, color string, enabled bool) string {
	if !enabled {
		return s
	}
	return color + s + assertReset
}

// RunAssertions evaluates every @assert expression against the run
// result and prints a per-assert pass/fail line.
//
// Failures are tinted red when the output writer is a terminal. When
// at least one assert fails, a trailing "exit status: N" line reports
// the process exit code the CLI is about to return, so a caller
// scanning the tail of the output sees the outcome without inferring
// it from the individual ✗ marks.
func RunAssertions(w io.Writer, result any, durationMS int64, actions, asserts []string, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	return RunAssertionsContext(context.Background(), w, result, durationMS, actions, asserts, verbosity, localSymbols...)
}

// RunAssertionsContext evaluates every @assert expression using the caller's execution context.
func RunAssertionsContext(ctx context.Context, w io.Writer, result any, durationMS int64, actions, asserts []string, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	return RunAssertionsContextWithPositions(ctx, w, result, durationMS, actions, asserts, nil, verbosity, localSymbols...)
}

// RunAssertionsContextWithPositions evaluates assertions and includes the
// matching source position in each failure when one is available. Positions
// are aligned by assertion index; zero positions are treated as unknown.
func RunAssertionsContextWithPositions(ctx context.Context, w io.Writer, result any, durationMS int64, actions, asserts []string, positions []compiler.Position, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	return RunAssertionsContextWithExpressionCompiler(ctx, w, result, durationMS, actions, asserts, positions, nil, verbosity, localSymbols...)
}

// RunAssertionsContextWithExpressionCompiler evaluates assertions using the
// source-local compiler attached to the prepared Flow source.
func RunAssertionsContextWithExpressionCompiler(ctx context.Context, w io.Writer, result any, durationMS int64, actions, asserts []string, positions []compiler.Position, expressionCompiler compiler.ExpressionCompiler, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	return RunAssertionsContextWithExpressionCompilerAndActionHistory(ctx, w, result, durationMS, actions, true, asserts, positions, expressionCompiler, verbosity, localSymbols...)
}

// RunAssertionsContextWithExpressionCompilerAndActionHistory evaluates assertions
// while distinguishing a complete history from its retained bounded suffix.
func RunAssertionsContextWithExpressionCompilerAndActionHistory(ctx context.Context, w io.Writer, result any, durationMS int64, actions []string, actionHistoryComplete bool, asserts []string, positions []compiler.Position, expressionCompiler compiler.ExpressionCompiler, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	cases := make([]assertionCase, len(asserts))
	for i, source := range asserts {
		current := assertionCase{source: source, position: assertionPosition(positions, i)}
		current.unavailable = func(shadowed bool) bool { return assertionReferencesBareActions(source, shadowed) }
		current.evaluate = func(env map[string]any) (any, string, error) {
			return evaluateAssertion(ctx, source, env, expressionCompiler)
		}
		cases[i] = current
	}
	return runAssertionCases(ctx, w, result, durationMS, actions, actionHistoryComplete, cases, verbosity, localSymbols)
}

// RunGeneratedAssertionsContext renders and runs build-time lowered @assert
// checks without compiling expressions at runtime.
func RunGeneratedAssertionsContext(ctx context.Context, w io.Writer, result any, durationMS int64, actions []string, actionHistoryComplete bool, assertions []GeneratedAssertion, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	cases := make([]assertionCase, len(assertions))
	for i, assertion := range assertions {
		current := assertionCase{source: assertion.Source, position: assertion.Position}
		current.unavailable = func(shadowed bool) bool { return assertion.ReferencesActions && !shadowed }
		current.evaluate = func(env map[string]any) (any, string, error) {
			if assertion.Evaluate == nil {
				return nil, assertionPhaseRuntime, errors.New("generated assertion evaluator is unavailable")
			}
			out, err := assertion.Evaluate(env)
			if err != nil {
				return nil, assertionPhaseRuntime, err
			}
			return out, "", nil
		}
		cases[i] = current
	}
	return runAssertionCases(ctx, w, result, durationMS, actions, actionHistoryComplete, cases, verbosity, localSymbols)
}

type assertionCase struct {
	source      string
	position    compiler.Position
	unavailable func(resultActionsShadowed bool) bool
	evaluate    func(env map[string]any) (any, string, error)
}

func assertionPosition(positions []compiler.Position, index int) compiler.Position {
	if index >= len(positions) {
		return compiler.Position{}
	}
	return positions[index]
}

func runAssertionCases(ctx context.Context, w io.Writer, result any, durationMS int64, actions []string, actionHistoryComplete bool, cases []assertionCase, verbosity int, localSymbols []map[string]compiler.SymbolNamespace) int {
	if len(cases) == 0 {
		return 0
	}
	color := terminal.IsTerminal(w)
	env := assertionEnvironment(ctx, result, durationMS, actions, firstSymbolNamespace(localSymbols))
	if verbosity >= 1 {
		_, _ = fmt.Fprintf(w, "\n🧪 ASSERTIONS (%d)\n", len(cases))
	}
	resultActionsShadowed := false
	if resultMap, ok := env["result"].(map[string]any); ok {
		_, resultActionsShadowed = resultMap["actions"]
	}
	failed := 0
	for _, current := range cases {
		location := assertionPositionPrefix(current.position)
		if !actionHistoryComplete && current.unavailable != nil && current.unavailable(resultActionsShadowed) {
			_, _ = fmt.Fprintf(w, "  %s %s%s  (unavailable: action history exceeded the observer retention limit)\n",
				paintAssert("✗", assertRed, color), location, current.source)
			failed++
			continue
		}
		out, phase, err := current.evaluate(env)
		if err != nil {
			if phase == assertionPhaseRuntime {
				_, _ = fmt.Fprintf(w, "  %s %s%s  (runtime: %v)\n",
					paintAssert("✗", assertRed, color), location, current.source, err)
			} else {
				_, _ = fmt.Fprintf(w, "  %s %s%s  (syntax: %v)\n",
					paintAssert("✗", assertRed, color), location, current.source, err)
			}
			failed++
			continue
		}
		if b, ok := out.(bool); ok && b {
			if verbosity >= 1 {
				_, _ = fmt.Fprintf(w, "  %s %s\n", paintAssert("✓", assertGreen, color), current.source)
			}
			continue
		}
		_, _ = fmt.Fprintf(w, "  %s %s%s  (got %v)\n",
			paintAssert("✗", assertRed, color), location, current.source, out)
		failed++
	}
	if failed > 0 {
		_, _ = fmt.Fprintf(w, "  %s\n", paintAssert(fmt.Sprintf("exit status: %d", 1), assertRed, color))
		return 1
	}
	if verbosity >= 1 {
		_, _ = fmt.Fprintf(w, "  %s\n", paintAssert("✓ all assertions passed", assertGreen, color))
	}
	return 0
}

// RunAssertionsContextWithPositionsAndActionHistory reports unavailable
// action-history checks without suppressing unrelated result assertions.
func RunAssertionsContextWithPositionsAndActionHistory(ctx context.Context, w io.Writer, result any, durationMS int64, actions []string, actionHistoryComplete bool, asserts []string, positions []compiler.Position, verbosity int, localSymbols ...map[string]compiler.SymbolNamespace) int {
	return RunAssertionsContextWithExpressionCompilerAndActionHistory(ctx, w, result, durationMS, actions, actionHistoryComplete, asserts, positions, nil, verbosity, localSymbols...)
}

// EvaluateAssertions evaluates assertions without rendering CLI output. It is
// shared with self-test so both paths use the same expression and symbol rules.
func EvaluateAssertions(result any, asserts []string, localSymbols ...map[string]compiler.SymbolNamespace) []error {
	return EvaluateAssertionsContext(context.Background(), result, asserts, localSymbols...)
}

// EvaluateAssertionsContext evaluates assertions without rendering output and preserves the caller's context.
func EvaluateAssertionsContext(ctx context.Context, result any, asserts []string, localSymbols ...map[string]compiler.SymbolNamespace) []error {
	return EvaluateAssertionsContextWithPositions(ctx, result, asserts, nil, localSymbols...)
}

// EvaluateAssertionsContextWithPositions evaluates assertions without
// rendering output and prefixes failures with their source position when known.
func EvaluateAssertionsContextWithPositions(ctx context.Context, result any, asserts []string, positions []compiler.Position, localSymbols ...map[string]compiler.SymbolNamespace) []error {
	return EvaluateAssertionsContextWithExpressionCompiler(ctx, result, asserts, positions, nil, localSymbols...)
}

// EvaluateAssertionsContextWithExpressionCompiler is the non-rendering variant
// of RunAssertionsContextWithExpressionCompiler.
func EvaluateAssertionsContextWithExpressionCompiler(ctx context.Context, result any, asserts []string, positions []compiler.Position, expressionCompiler compiler.ExpressionCompiler, localSymbols ...map[string]compiler.SymbolNamespace) []error {
	if len(asserts) == 0 {
		return nil
	}
	env := assertionEnvironment(ctx, result, 0, nil, firstSymbolNamespace(localSymbols))
	var failures []error
	for i, src := range asserts {
		location := assertionSourcePrefix(positions, i)
		out, phase, err := evaluateAssertion(ctx, src, env, expressionCompiler)
		if err != nil {
			failures = append(failures, fmt.Errorf("%sassert %q %s: %w", location, src, phase, err))
			continue
		}
		passed, ok := out.(bool)
		if !ok || !passed {
			failures = append(failures, fmt.Errorf("%sassert %q failed (got %v)", location, src, out))
		}
	}
	return failures
}

func assertionSourcePrefix(positions []compiler.Position, index int) string {
	if index >= len(positions) {
		return ""
	}
	return assertionPositionPrefix(positions[index])
}

func assertionPositionPrefix(position compiler.Position) string {
	if position.File == "" || position.Line <= 0 {
		return ""
	}
	return fmt.Sprintf("%s:%d: ", position.File, position.Line)
}

func assertionReferencesBareActions(src string, actionsShadowed bool) bool {
	if actionsShadowed {
		return false
	}
	if !strings.Contains(src, "actions") {
		return false
	}
	cleanExpr := strings.TrimSpace(compiler.StripExprComments(src))
	if strings.HasPrefix(cleanExpr, ".") {
		cleanExpr = compiler.PreprocessDots(cleanExpr)
	}
	tree, err := parser.Parse(cleanExpr)
	if err != nil {
		return false
	}
	return ast.Find(tree.Node, func(node ast.Node) bool {
		identifier, ok := node.(*ast.IdentifierNode)
		return ok && identifier.Value == "actions"
	}) != nil
}

// AssertionsReferenceActionHistory reports whether any assertion reads the
// runner-provided actions history variable rather than a result field.
func AssertionsReferenceActionHistory(asserts []string) bool {
	for _, assertion := range asserts {
		if assertionReferencesBareActions(assertion, false) {
			return true
		}
	}
	return false
}

func assertionEnvironment(ctx context.Context, result any, durationMS int64, actions []string, localSymbols map[string]compiler.SymbolNamespace) map[string]any {
	normalized := JSONMapView(result)
	env := map[string]any{
		"result":                    normalized,
		compiler.ExpressionRootName: normalized,
		"duration_ms":               durationMS,
		"actions":                   actions,
	}
	if normalizedMap, ok := normalized.(map[string]any); ok {
		maps.Copy(env, normalizedMap)
	}
	env = MergeGeneratedCLIEnvironment(ctx, env)
	return compiler.MergeSymbolNamespaces(compiler.WithLocalSymbols(ctx, localSymbols), env)
}

func firstSymbolNamespace(namespaces []map[string]compiler.SymbolNamespace) map[string]compiler.SymbolNamespace {
	if len(namespaces) == 0 {
		return nil
	}
	return namespaces[0]
}

func evaluateAssertion(ctx context.Context, src string, env map[string]any, expressionCompiler compiler.ExpressionCompiler) (value any, phase string, err error) {
	trimmed := strings.TrimSpace(compiler.StripExprComments(src))
	cleanExpr := trimmed
	if strings.HasPrefix(trimmed, ".") {
		cleanExpr = compiler.PreprocessDots(trimmed)
	}
	if expressionCompiler != nil {
		program, compileErr := compiler.CompileRuntimeExpression(cleanExpr, compiler.Position{}, expressionCompiler)
		if compileErr != nil {
			return nil, assertionPhaseSyntax, compileErr
		}
		output, runErr := program.EvaluateEnvironment(ctx, env)
		if runErr != nil {
			return nil, assertionPhaseRuntime, runErr
		}
		return output, "", nil
	}
	program, err := compiler.CompileExpression(cleanExpr, expr.Env(env))
	if err != nil {
		return nil, assertionPhaseSyntax, err
	}
	output, err := compiler.RunExpression(ctx, program, env)
	if err != nil {
		return nil, assertionPhaseRuntime, err
	}
	return output, "", nil
}

// JSONMapView applies JSON tags to struct outputs before expr evaluation.
func JSONMapView(value any) any {
	if value == nil {
		return nil
	}
	if _, ok := value.(map[string]any); ok {
		return value
	}
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return value
	}
	return normalized
}
