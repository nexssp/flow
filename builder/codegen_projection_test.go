package builder

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	exprparser "github.com/expr-lang/expr/parser"
)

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
				"GeneratedProjectionCall(callee, arguments)",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree, err := exprparser.Parse(test.source)
			if err != nil {
				t.Fatalf("parse expression: %v", err)
			}
			code, err := generatedProjectionNodeCode(tree.Node, "environment")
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
	code, err := generatedProjectionNodeCode(tree.Node, "environment")
	if err != nil {
		t.Fatalf("lower expression: %v", err)
	}
	if !strings.Contains(code, "runner.GeneratedProjectionIsNil(left)") {
		t.Fatalf("generated nil-coalescing does not use nil-aware check:\n%s", code)
	}
	if strings.Contains(code, "left != nil") {
		t.Fatalf("generated nil-coalescing still uses interface-only nil comparison:\n%s", code)
	}
}
