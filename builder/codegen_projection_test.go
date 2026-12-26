package builder

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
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
