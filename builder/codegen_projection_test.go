package builder

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	exprast "github.com/expr-lang/expr/ast"
	exprparser "github.com/expr-lang/expr/parser"
)

func generatedProjectionNodeCode(node exprast.Node) (string, error) {
	return generatedProjectionAssignStatements(node, "environment", nil, "generatedProjectionValue")
}

func TestGenerateKernelProgramLowersStaticProjectionLiteral(t *testing.T) {
	const source = `@require runtime
runtime.noop -> {
  invoice_id: "INV-TEST",
  lines: [{ sku: "A-17", quantity: 2 }]
} -> runtime.noop`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "projection-codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, "runner.NewGeneratedLiteral(") || !strings.Contains(program.graphSource, "map[string]any") || !strings.Contains(program.graphSource, "[]any") {
		t.Fatalf("generated graph omitted recursively emitted projection literals:\n%s", program.graphSource)
	}
	generated := generatedProgramSource(program, strings.Repeat("d", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "projection_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated projection Go is not syntactically valid: %v\n%s", err, generated)
	}
	if strings.Contains(generated, "extensions/projection") || strings.Contains(generated, "expr-lang") {
		t.Fatalf("generated program retained projection parser/evaluator dependencies:\n%s", generated)
	}
}

func TestGeneratedProjectionCallbackOmitsUnusedItemEnvironment(t *testing.T) {
	callback, err := generatedProjectionCallbackFunction(&exprast.StringNode{Value: "stable"}, "environment", nil)
	if err != nil {
		t.Fatalf("generatedProjectionCallbackFunction: %v", err)
	}
	if strings.Contains(callback, "itemEnvironment") || strings.Contains(callback, "rootFields") {
		t.Fatalf("constant callback declares unused environment values:\n%s", callback)
	}
	source := "package main\nfunc callback() any { return " + callback + " }\n"
	if _, err := parser.ParseFile(token.NewFileSet(), "projection_callback.go", source, parser.AllErrors); err != nil {
		t.Fatalf("generated constant callback is invalid Go: %v\n%s", err, source)
	}
}

func TestGenerateKernelProgramLowersDynamicProjectionAtSourcePosition(t *testing.T) {
	const source = "@require runtime\nruntime.noop -> { value: .name, count: .count + 2 } -> runtime.noop"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "dynamic-projection.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, "runner.NewGeneratedProjection(") || !strings.Contains(program.graphSource, "GeneratedProjectionBinary") {
		t.Fatalf("generated graph omitted direct dynamic projection code:\n%s", program.graphSource)
	}
	generated := generatedProgramSource(program, strings.Repeat("e", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "dynamic_projection_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated dynamic projection Go is not syntactically valid: %v\n%s", err, generated)
	}
	if strings.Contains(generated, "expr-lang") || strings.Contains(generated, "extensions/projection") {
		t.Fatalf("generated program retained expression parser/evaluator dependencies:\n%s", generated)
	}
}

func TestGeneratedProjectionSimpleValuesAvoidNestedClosures(t *testing.T) {
	tree, err := exprparser.Parse(`"hello"`)
	if err != nil {
		t.Fatalf("parse expression: %v", err)
	}
	code, err := generatedProjectionNodeCode(tree.Node)
	if err != nil {
		t.Fatalf("lower expression: %v", err)
	}
	if strings.Contains(code, "func(") {
		t.Fatalf("simple literal lowered to nested closure:\n%s", code)
	}
	if !strings.Contains(code, `generatedProjectionValue = "hello"`) {
		t.Fatalf("simple literal lowering = %s", code)
	}
}

func TestGeneratedProjectionCallNodeLowersDynamicTargets(t *testing.T) {
	tests := []struct {
		name     string
		source   string
		contains []string
	}{
		{
			name:   "function-valued identifier",
			source: "handler(3)",
			contains: []string{
				"GeneratedProjectionCallNamedOrValue",
				`"handler"`,
			},
		},
		{
			name:   "member method",
			source: `record.transform("Flow")`,
			contains: []string{
				"GeneratedProjectionMember",
				"GeneratedProjectionCall(",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree, err := exprparser.Parse(test.source)
			if err != nil {
				t.Fatalf("parse expression: %v", err)
			}
			code, err := generatedProjectionNodeCode(tree.Node)
			if err != nil {
				t.Fatalf("lower expression: %v", err)
			}
			for _, fragment := range test.contains {
				if !strings.Contains(code, fragment) {
					t.Errorf("generated call code omits %q:\n%s", fragment, code)
				}
			}
		})
	}
}

func TestGeneratedProjectionCoalesceUsesNilAwareCheck(t *testing.T) {
	tree, err := exprparser.Parse(`present ?? "fallback"`)
	if err != nil {
		t.Fatalf("parse expression: %v", err)
	}
	code, err := generatedProjectionNodeCode(tree.Node)
	if err != nil {
		t.Fatalf("lower expression: %v", err)
	}
	if !strings.Contains(code, "runner.GeneratedProjectionIsNil(generatedProjectionValueLeft)") {
		t.Fatalf("generated nil-coalescing does not use nil-aware check:\n%s", code)
	}
	if strings.Contains(code, "left != nil") {
		t.Fatalf("generated nil-coalescing still uses interface-only nil comparison:\n%s", code)
	}
}

func TestGenerateKernelProgramLowersAdditionalProjectionBuiltins(t *testing.T) {
	expressions := []string{
		`fromJSON(toJSON({ ok: true }))`,
		`concat([1], [2])`,
		`flatten([[1], [2]])`,
		`reverse([1, 2])`,
		`sort([2, 1])`,
		`max(1, 2)`,
		`count([1, 2, 3], # > 1)`,
		`now()`,
		`get({ a: 1 }, "a")`,
		`first([1])`,
		`last([1])`,
		`keys({ a: 1 })`,
		`values({ a: 1 })`,
		`toPairs({ a: 1 })`,
		`fromPairs([["a", 1]])`,
		`toBase64("x")`,
		`fromBase64("eA==")`,
	}
	for _, expression := range expressions {
		t.Run(expression, func(t *testing.T) {
			source := "@require runtime\nruntime.noop -> { value: " + expression + " } -> runtime.noop"
			compiled := compileCodegenSource(t, source)
			program, err := generateKernelProgram(source, compiled, "projection-builtins.nflow")
			if err != nil {
				t.Fatalf("generateKernelProgram: %v", err)
			}
			generated := generatedProgramSource(program, strings.Repeat("f", 64))
			if _, err := parser.ParseFile(token.NewFileSet(), "projection_builtins_generated.go", generated, parser.AllErrors); err != nil {
				t.Fatalf("generated projection builtin Go is not syntactically valid: %v\n%s", err, generated)
			}
		})
	}
}

func TestGenerateKernelProgramHasNoImmediateExpressionClosures(t *testing.T) {
	const source = `@func checks.double(value int) int = value * 2
@assert: sum([1, 2, 3]) == 6
{ items: [1, 2, 3], nested: { active: true } }
-> {
  total: sum(.items),
  doubled: map(.items, checks.double(#)),
  active: .nested.active && true,
  label: f"${.nested.active}:${len(.items)}",
  picked: (.items | filter(# > 1) | map(# * 2)),
  fallback: .missing ?? "none",
  slice: .items[1:]
}`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if strings.Contains(program.graphSource, "func() (any, error)") {
		t.Fatalf("generated expressions still contain immediately-invoked closures:\n%s", program.graphSource)
	}
}
