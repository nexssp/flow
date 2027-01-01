package builder

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	flowrequire "github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func compileCodegenSource(t *testing.T, source string) runner.Compilation {
	t.Helper()
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), cfg, source, "codegen.nflow")
	if err != nil {
		t.Fatalf("preflight test Flow source: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("compile test Flow source for precompiled generation: %v", err)
	}
	return compiled
}

// Parity with the source runner's persistence ban (Step 3 / A4d):
// precompiled codegen refuses to generate a secret-bearing atom at all,
// so a builder-produced program can never journal or persist it — the
// identical source program is refused by runnerAtomAdvisor. The atom
// carries a secret boundary via an ArgSecret argument fed from a
// @schema secret field, exactly like the source-path tests in
// runner/secret_sink_test.go.
func TestGenerateKernelProgramRejectsSecretBearingAtom(t *testing.T) {
	consume := action.New("test.consume_secret", func(_ context.Context, _ map[string]any) (map[string]any, error) {
		return map[string]any{"accepted": true}, nil
	}).Build()
	bundle := compiler.Bundle{
		ID:        "codegen-secret-rejection-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{consume}}},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"test.consume_secret": {{Name: "api_key", Kind: compiler.ArgSecret}},
		},
	}
	cfg, err := runner.BuildConfig(append(native.Bundles(), bundle))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	const source = `@schema Request {
  APIKey secret ` + "`json:\"api_key\"`" + `
}
@pipeline handle(request: Request)
  test.consume_secret(api_key: .api_key)
@end
pipeline.handle`
	prepared, err := runner.Preflight(t.Context(), cfg, source, "codegen.nflow")
	if err != nil {
		t.Fatalf("preflight test Flow source: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("compile test Flow source for precompiled generation: %v", err)
	}
	_, err = generateKernelProgram(source, compiled, "codegen.nflow")
	if err == nil {
		t.Fatal("generateKernelProgram error = nil, want secret-boundary rejection")
	}
	if !strings.Contains(err.Error(), "secret-boundary handling") {
		t.Fatalf("generateKernelProgram error = %q, want secret-boundary handling rejection", err.Error())
	}
	if !strings.Contains(err.Error(), "use nflow build --embedded") {
		t.Fatalf("generateKernelProgram error = %q, want embedded-build guidance", err.Error())
	}
}

func TestGenerateKernelProgramEmitsBareActionPipeline(t *testing.T) {
	const source = "runtime.noop -> runtime.noop"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "codegen.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if got, want := strings.Join(program.atomNames, ","), "runtime.noop,runtime.noop"; got != want {
		t.Fatalf("generated atom names = %q, want %q", got, want)
	}
	if !strings.Contains(program.graphSource, "action.PipeAny(\"flow.generated.pipe\"") {
		t.Fatalf("generated program did not statically compose the Kernel pipeline:\n%s", program.graphSource)
	}
	if !strings.Contains(program.graphSource, "runner.NewGeneratedAction(\"runtime.noop\", runner.GeneratedPosition{") {
		t.Fatalf("generated program did not emit positioned Kernel leaves:\n%s", program.graphSource)
	}

	generatedSource := generatedProgramSource(program, strings.Repeat("a", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "program_generated.go", generatedSource, parser.AllErrors); err != nil {
		t.Fatalf("generated program Go is not syntactically valid: %v\n%s", err, generatedSource)
	}
	if strings.Contains(generatedSource, source) {
		t.Fatalf("generated program contains the original .nflow source text:\n%s", generatedSource)
	}
	for _, forbidden := range []string{"compiler.BuildWithOptions", "compiler.BuildActionGraph", "compiler.PipeExpr"} {
		if strings.Contains(generatedSource, forbidden) {
			t.Errorf("generated program contains forbidden runtime graph reconstruction %q:\n%s", forbidden, generatedSource)
		}
	}
}

func TestGenerateKernelProgramSupportsStaticOnErrorKindRouting(t *testing.T) {
	for _, test := range []struct {
		name   string
		source string
		want   []string
	}{
		{
			name:   "short form",
			source: "@require on_error\n@on_error error.passthrough\nruntime.noop",
			want:   []string{`ElseTarget: "error.passthrough"`},
		},
		{
			name:   "single else block",
			source: "@require on_error\n@on_error {\n  else -> error.passthrough\n}\nruntime.noop",
			want:   []string{`ElseTarget: "error.passthrough"`},
		},
		{
			name:   "ordered string and symbol rules with else",
			source: "@require on_error\n@on_error {\n  when error.kind == \"Validation\" -> error.info\n  when error.kind == xerr.KindTimeout -> error.passthrough\n  else -> error.passthrough\n}\nruntime.noop",
			want: []string{
				`onerruntime.GeneratedRouting{ElseTarget: "error.passthrough", Rules: []onerruntime.KindRule{`,
				`{Kind: "Validation", Target: "error.info"},`,
				`{Kind: "Timeout", Target: "error.passthrough"},`,
			},
		},
		{
			name:   "symbol rule without else",
			source: "@require on_error\n@on_error { when error.kind == xerr.KindNotFound -> error.passthrough }\nruntime.noop",
			want: []string{
				`onerruntime.GeneratedRouting{ElseTarget: "", Rules: []onerruntime.KindRule{`,
				`{Kind: "NotFound", Target: "error.passthrough"},`,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled := compileCodegenSource(t, test.source)
			program, err := generateKernelProgram(test.source, compiled, "on-error.nflow")
			if err != nil {
				t.Fatalf("generateKernelProgram: %v", err)
			}
			previous := -1
			for _, want := range test.want {
				index := strings.Index(program.graphSource, want)
				if index < 0 {
					t.Fatalf("generated metadata omitted %q:\n%s", want, program.graphSource)
				}
				if strings.Contains(want, "Kind:") {
					if index <= previous {
						t.Fatalf("generated on_error rules are not in source order:\n%s", program.graphSource)
					}
					previous = index
				}
			}
			if !program.needsOnErrorRuntime {
				t.Fatal("generated program did not include the parser-free on_error runtime")
			}
		})
	}
}

func TestGenerateKernelProgramRejectsUnsupportedOnErrorConditionsAtRulePosition(t *testing.T) {
	for _, test := range []struct {
		name      string
		source    string
		wantError string
		wantPos   compiler.Position
	}{
		{
			name: "function outside generated subset",
			source: `@require on_error
				@on_error {
				  when ceil(1.2) == 2 -> error.passthrough
				}
				runtime.noop`,
			wantError: `function "ceil" is not in the generated subset`,
			wantPos:   compiler.Position{File: "codegen.nflow", Line: 3, Col: 7},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled := compileCodegenSource(t, test.source)
			_, err := generateKernelProgram(test.source, compiled, "conditional-on-error.nflow")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("generateKernelProgram error = %v, want substring %q", err, test.wantError)
			}
			position, ok := compiler.PositionOf(err)
			if !ok || position != test.wantPos {
				t.Fatalf("error position = %#v, found %t; want %#v", position, ok, test.wantPos)
			}
		})
	}
}

func TestGenerateKernelProgramLowersConditionalOnErrorToDirectGo(t *testing.T) {
	const source = `@require on_error
@func rules.isInvoice(message string) bool = message contains "invoice"
@on_error {
  when rules.isInvoice(error.message) -> error.info
  when error.kind == "Validation" && error.message contains "invoice" -> error.info
  when error.kind in [xerr.KindTimeout, xerr.KindUnavailable] -> error.passthrough
  when error.kind != "NotFound" -> error.passthrough
  else -> error.passthrough
}
runtime.noop`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "conditional-on-error.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	for _, want := range []string{
		`onerruntime.GeneratedRouting{ElseTarget: "error.passthrough", Rules: []onerruntime.KindRule{`,
		`{Target: "error.info", Match: func(ctx context.Context, request any, err error) (bool, error) {`,
		`onerruntime.PipelineErrorEnvironment(ctx, request, err)`,
		`onerruntime.GeneratedConditionMatched(value, evalErr)`,
		`runner.GeneratedProjectionSetFunctions(environment,`,
		`"rules.isInvoice"`,
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Fatalf("generated on_error metadata omitted %q:\n%s", want, program.graphSource)
		}
	}
	if got := strings.Count(program.graphSource, "Match: func("); got != 4 {
		t.Fatalf("generated on_error match rule count = %d, want 4:\n%s", got, program.graphSource)
	}
	generated := generatedProgramSource(program, strings.Repeat("e", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "conditional_on_error_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated conditional @on_error Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestGenerateKernelProgramRejectsEmptyOnErrorAtDirectivePosition(t *testing.T) {
	const source = "@require on_error\n@on_error {\n}\nruntime.noop"
	compiled := compileCodegenSource(t, source)
	_, err := generateKernelProgram(source, compiled, "empty-on-error.nflow")
	if err == nil || !strings.Contains(err.Error(), "kind rule or a non-empty else target") {
		t.Fatalf("generateKernelProgram error = %v, want empty @on_error target rejection", err)
	}
	position, ok := compiler.PositionOf(err)
	if !ok || position != (compiler.Position{File: "empty-on-error.nflow", Line: 2, Col: 1}) {
		t.Fatalf("error position = %#v, found %t; want empty-on-error.nflow:2:1", position, ok)
	}
}

func TestGenerateKernelProgramEmptyActionArgumentsPreserveInput(t *testing.T) {
	const source = `"seed" -> runtime.noop()`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "empty-args.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, `runner.NewGeneratedAction("runtime.noop", runner.GeneratedPosition{`) {
		t.Fatalf("empty action arguments did not lower to a pass-through action:\n%s", program.graphSource)
	}
	if strings.Contains(program.graphSource, "NewGeneratedActionWithArguments") {
		t.Fatalf("empty action arguments were lowered as an argument-map call:\n%s", program.graphSource)
	}
}

func TestGenerateKernelProgramEmitsLiteralInputAndArguments(t *testing.T) {
	const source = `["seed", 2.5] -> runtime.noop(value: {nested: [true, null], count: 3.5}) -> runtime.noop`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "literal-input.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if got, want := strings.Join(program.atomNames, ","), "literal,runtime.noop,runtime.noop"; got != want {
		t.Fatalf("generated step names = %q, want %q", got, want)
	}
	for _, want := range []string{
		"runner.NewGeneratedLiteral(",
		"runner.NewGeneratedActionWithArguments(",
		"map[string]any{",
		"[]any{",
		"float64(2.5)",
		"float64(3.5)",
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated Kernel program lacks %q:\n%s", want, program.graphSource)
		}
	}
	generatedSource := generatedProgramSource(program, strings.Repeat("c", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "program_generated.go", generatedSource, parser.AllErrors); err != nil {
		t.Fatalf("generated program Go is not syntactically valid: %v\n%s", err, generatedSource)
	}
	if strings.Contains(generatedSource, source) {
		t.Fatalf("generated program contains the original .nflow source text:\n%s", generatedSource)
	}
}

func TestGenerateKernelProgramEmitsFileLocalTypedSymbols(t *testing.T) {
	const source = `@symbols policy {
	role: "reviewer"
	bare
	text: string = "typed"
	attempts: int = 3
	rate: float64 = 1.25
	enabled: bool = true
	timeout: duration = 1500ms
}
runtime.noop(value: {
	role: policy.role,
	bare: policy.bare,
	text: policy.text,
	attempts: policy.attempts,
	rate: policy.rate,
	enabled: policy.enabled,
	timeout: policy.timeout,
	nested: [policy.attempts, {duration: policy.timeout}],
}) -> runtime.noop(attempts: policy.attempts, timeout: policy.timeout)`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "symbols.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	for _, want := range []string{
		`compileMeta["symbols"] = map[string]compiler.SymbolNamespace{`,
		`compiler.TypedSymbolValue{Type:"string",Value:"typed"}`,
		`compiler.TypedSymbolValue{Type:"int",Value:int(3)}`,
		`compiler.TypedSymbolValue{Type:"float64",Value:float64(1.25)}`,
		`compiler.TypedSymbolValue{Type:"bool",Value:true}`,
		`compiler.TypedSymbolValue{Type:"duration",Value:time.Duration(1500000000)}`,
		`request["attempts"] = int(3)`,
		`request["timeout"] = time.Duration(1500000000)`,
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	if !program.needsTime {
		t.Fatal("generated program must import time for native duration values")
	}
	generated := generatedProgramSource(program, strings.Repeat("d", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "symbols_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated program Go is invalid: %v\n%s", err, generated)
	}
}

func TestGeneratedFactoryPreservesAllowedDirectiveMetadata(t *testing.T) {
	compiledMeta := map[string]any{
		"description":   "safe runtime description",
		"version":       "1.2.3",
		"nflow_version": ">=0.133.0",
		"require": []flowrequire.Requirement{{
			Import:           "github.com/example/workflow",
			Version:          "v1.2.3",
			LocalPath:        "/private/build/local/workflow",
			ModuleRoot:       "/private/build/modules/workflow",
			SourceModuleRoot: "/private/build/source/workflow",
			Options:          map[string]string{"z": "last", "a": "first"},
		}},
	}
	compiler.SetSourceLines(compiledMeta, []compiler.SourceLine{{Origins: []compiler.Position{{File: "/private/build/workflow.nflow", Line: 5, Col: 1}}}})
	meta, err := generatedCompileMetadataFrom(compiledMeta, "workflow.nflow")
	if err != nil {
		t.Fatalf("generatedCompileMetadataFrom: %v", err)
	}
	program := generatedKernelProgram{
		graphSource: emitGeneratedKernelProgram([]generatedKernelStep{{
			name:       "runtime.noop",
			actionExpr: `runner.NewGeneratedAction("runtime.noop", runner.GeneratedPosition{File: "workflow.nflow", Line: 5, Col: 1})`,
		}}, meta),
		atomNames:   []string{"runtime.noop"},
		description: meta.description,
		sourceName:  "workflow.nflow",
	}
	generated := generatedProgramSource(program, strings.Repeat("b", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "program_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated program Go is not syntactically valid: %v\n%s", err, generated)
	}
	for _, want := range []string{
		`compileMeta["description"] = "safe runtime description"`,
		`compileMeta["version"] = "1.2.3"`,
		`compileMeta["nflow_version"] = ">=0.133.0"`,
		`compileMeta["require"] = []map[string]any{`,
		`"Options": map[string]string{"a": "first","z": "last",}`,
		`compiler.SetSourceLines(compileMeta, []compiler.SourceLine{`,
		`{File: "workflow.nflow", Line: 5, Col: 1},`,
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("generated source lacks %q:\n%s", want, generated)
		}
	}
	if strings.Contains(generated, "extensions/require") {
		t.Fatalf("generated source imports the compile-time require extension:\n%s", generated)
	}
	if strings.Contains(generated, "/private/build/") {
		t.Fatalf("generated source leaked the absolute build path:\n%s", generated)
	}
	for _, forbidden := range []string{`"LocalPath"`, `"ModuleRoot"`, `"SourceModuleRoot"`} {
		if strings.Contains(generated, forbidden) {
			t.Errorf("generated source retained requirement field %s:\n%s", forbidden, generated)
		}
	}
}

func TestGenerateKernelProgramRejectsUnsupportedSyntax(t *testing.T) {
	compiled := compileCodegenSource(t, "runtime.noop")
	for _, test := range []struct {
		name      string
		source    string
		wantError string
		parseAST  bool
		wantPos   compiler.Position
	}{
		{
			name:      "pipeline declaration",
			source:    "pipeline.example",
			wantError: `unknown pipeline "pipeline.example"; declare it with @pipeline example ... @end`,
			parseAST:  true,
		},
		{
			name:      "source import",
			source:    "@include \"child.nflow\"\nruntime.noop",
			wantError: "@include directives do not match prepared source modules",
			wantPos:   compiler.Position{File: "codegen.nflow", Line: 1, Col: 1},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := compiled
			if test.parseAST {
				expr, err := compiler.NewParser(t.Context(), compiler.NewOperatorTable(), test.source).Parse()
				if err != nil {
					t.Fatalf("parse unsupported test expression: %v", err)
				}
				candidate.AST = expr
			}
			_, err := generateKernelProgram(test.source, candidate, "codegen.nflow")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("generateKernelProgram error = %v, want substring %q", err, test.wantError)
			}
			if test.wantPos != (compiler.Position{}) {
				position, ok := compiler.PositionOf(err)
				if !ok || position != test.wantPos {
					t.Fatalf("error position = %#v, found %t; want %#v", position, ok, test.wantPos)
				}
			}
		})
	}
}

func TestGenerateKernelProgramEmitsStaticControlFlow(t *testing.T) {
	const source = `@require runtime
parallel {
  first: if (false) { runtime.fail ( message: "unselected then" ) } else if (true) { "chosen" } else { runtime.fail ( message: "unselected else" ) },
  second: if (false) { runtime.fail ( message: "unselected false" ) } else { "fallback" },
  pass: if (false) { runtime.fail ( message: "unselected omitted else" ) },
	  flat: (["flat-one"] & ["flat-two"]),
  nested: parallel { nested_one: "nested-one", nested_two: "nested-two" },
} -> runtime.noop`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "control-flow.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if got, want := strings.Join(program.atomNames, ","), "parallel,runtime.noop"; got != want {
		t.Fatalf("generated pipeline names = %q, want %q", got, want)
	}
	for _, want := range []string{
		"runner.NewGeneratedNamedParallel([]runner.GeneratedNamedParallelBranch{",
		"runner.NewGeneratedIf(false, runner.GeneratedPosition{",
		"runner.NewGeneratedIf(true, runner.GeneratedPosition{",
		"runner.NewGeneratedParallel([]runner.GeneratedParallelBranch{",
		"Label:\"first\"",
		"Label:\"pass\"",
		"Name:\"value\", DirectValue:true",
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated control-flow graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	generatedSource := generatedProgramSource(program, strings.Repeat("d", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "control_flow_generated.go", generatedSource, parser.AllErrors); err != nil {
		t.Fatalf("generated control-flow Go is not syntactically valid: %v\n%s", err, generatedSource)
	}
}

func TestGenerateKernelProgramOutlinesRepeatedPipelineHelpers(t *testing.T) {
	const source = "@pipeline first\n  runtime.noop\n@end\npipeline.first -> pipeline.first"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "pipeline-helpers.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if got := strings.Count(program.graphSource, "func generatedPipelineActionHelper"); got != 1 {
		t.Fatalf("generated pipeline helper declarations = %d, want 1\n%s", got, program.graphSource)
	}
	if got := strings.Count(program.graphSource, "generatedPipelineActionHelper0("); got != 3 {
		t.Fatalf("generated pipeline helper references = %d, want 1 declaration and 2 call sites\n%s", got, program.graphSource)
	}
}

func TestGenerateKernelProgramLowersDynamicConditionToDirectGo(t *testing.T) {
	const source = "@require runtime\nruntime.noop -> if (.enabled && input.request == \"original\") { \"yes\" } else { \"no\" }"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "dynamic-condition.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	for _, want := range []string{
		"runner.NewGeneratedDynamicIfReferencing(func(env map[string]any) (any, error)",
		`[]string{"__root__", "input"}`,
		`runner.GeneratedProjectionLookup(env, "__root__")`,
		`runner.GeneratedProjectionLookup(env, "input")`,
		`runner.GeneratedProjectionBinary("==", generatedExpressionResultRightLeft, generatedExpressionResultRightRight)`,
		`runner.GeneratedProjectionCondition(generatedExpressionResultLeft)`,
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Errorf("generated dynamic-if graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	generatedSource := generatedProgramSource(program, strings.Repeat("d", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "dynamic_if_generated.go", generatedSource, parser.AllErrors); err != nil {
		t.Fatalf("generated dynamic-if Go is not syntactically valid: %v\n%s", err, generatedSource)
	}
}

func TestGenerateKernelProgramLowersProjectionUniq(t *testing.T) {
	const source = `@require runtime
runtime.noop -> { values: uniq(input.values) }`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "projection-uniq.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, "runner.GeneratedProjectionUniq(generatedProjectionResultEntry0Argument)") {
		t.Fatalf("generated projection did not lower uniq to its runtime helper:\n%s", program.graphSource)
	}
	generatedSource := generatedProgramSource(program, strings.Repeat("d", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "projection_uniq_generated.go", generatedSource, parser.AllErrors); err != nil {
		t.Fatalf("generated projection Go is not syntactically valid: %v\n%s", err, generatedSource)
	}
}

func TestGenerateKernelProgramDoesNotEmbedUnusedFunctionsInDynamicCondition(t *testing.T) {
	const source = `@require runtime
@func rules.isPositive(value int) bool = value > 0
@func rules.unused(value int) bool = value > 0
runtime.noop -> if (input.value > 0) { "yes" } else { "no" }`
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "unused-condition-functions.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if strings.Contains(program.graphSource, "runner.GeneratedProjectionSetFunctions(") {
		t.Fatalf("dynamic if without @func calls embedded the function map:\n%s", program.graphSource)
	}
}

func TestGenerateKernelProgramLowersInterpolatedDynamicCondition(t *testing.T) {
	const source = "@require runtime\nruntime.noop -> if (f\"${.kind}\" == \"yes\") { \"yes\" } else { \"no\" }"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "interpolated-condition.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, "runner.NewGeneratedDynamicIfReferencing(") || !strings.Contains(program.graphSource, "runner.GeneratedProjectionString(generatedExpressionResultLeftArgument)") || !strings.Contains(program.graphSource, `runner.GeneratedProjectionBinary("==", generatedExpressionResultLeft, generatedExpressionResultRight)`) {
		t.Fatalf("generated interpolated condition was not lowered to direct Go:\n%s", program.graphSource)
	}
}

func TestGenerateKernelProgramRejectsUnsupportedDynamicConditionAtSourcePosition(t *testing.T) {
	const source = "@require runtime\nruntime.noop -> if (ceil(input.value) == 1) { \"yes\" } else { \"no\" }"
	compiled := compileCodegenSource(t, source)
	_, err := generateKernelProgram(source, compiled, "unsupported-if.nflow")
	if err == nil || !strings.Contains(err.Error(), `function "ceil" is not in the generated subset`) {
		t.Fatalf("generateKernelProgram error = %v, want unsupported dynamic condition diagnostic", err)
	}
	conditionOffset := strings.Index(source, "ceil(input.value)")
	lineStart := strings.LastIndex(source[:conditionOffset], "\n")
	want := compiler.Position{File: "unsupported-if.nflow", Line: 2, Col: conditionOffset - lineStart}
	if position, ok := compiler.PositionOf(err); !ok || position != want {
		t.Fatalf("error position = %#v, found %t; want condition position %#v", position, ok, want)
	}
}

func TestGenerateKernelProgramAssertionMetadataUsesPortableSourceName(t *testing.T) {
	const source = "@require runtime\n@assert: true\nruntime.noop"
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	buildPath := filepath.Join(t.TempDir(), "private-build-directory", "flow.nflow")
	prepared, err := runner.Preflight(t.Context(), cfg, source, buildPath)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
	}
	program, err := generateKernelProgram(source, compiled, "portable.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !strings.Contains(program.graphSource, `Position: compiler.Position{File: "portable.nflow"`) {
		t.Fatalf("generated assertion metadata does not use portable source name:\n%s", program.graphSource)
	}
	if strings.Contains(program.graphSource, "private-build-directory") {
		t.Fatalf("generated assertion metadata leaked the build-machine path:\n%s", program.graphSource)
	}
}

func TestGenerateKernelProgramLowersInlineAssertDotPathLikeSource(t *testing.T) {
	const source = "@require runtime\nassert(.amount > 0, \"amount must be positive\") -> runtime.noop"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "inline-assert.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	for _, want := range []string{
		`runner.NewGeneratedInlineAssert(`,
		`runner.GeneratedProjectionLookup(environment, "amount")`,
		`runner.GeneratedProjectionBinary(">", generatedExpressionResultLeft, generatedExpressionResultRight)`,
	} {
		if !strings.Contains(program.graphSource, want) {
			t.Fatalf("generated inline assert graph lacks %q:\n%s", want, program.graphSource)
		}
	}
	generated := generatedProgramSource(program, strings.Repeat("a", 64))
	if _, err := parser.ParseFile(token.NewFileSet(), "inline_assert_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated inline-assert Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestGenerateKernelProgramLowersStreamPipelines(t *testing.T) {
	const source = "@require fs\nfs.walk ( dir: \".\" ) -> collect"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "stream.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("e", 64))
	for _, want := range []string{"runner.NewGeneratedStreamAction(", `"fs.walk"`, `"collect"`} {
		if !strings.Contains(generated, want) {
			t.Fatalf("generated stream program lacks %q:\n%s", want, generated)
		}
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "stream_generated.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("generated stream Go is not syntactically valid: %v\n%s", err, generated)
	}
}

func TestGenerateKernelProgramLowersSchemaValidateAction(t *testing.T) {
	const source = "@require schema\n@schema Payload {\n  Name string `json:\"name\"`\n}\n{ name: \"Ada\" } -> schema.validate(name: \"Payload\")"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "schema-validate.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	if !program.needsSchemaRuntime {
		t.Fatal("schema.validate does not request the parser-free schema runtime")
	}
	for _, want := range []string{
		"runner.NewGeneratedSchemaValidateAction(generatedSchemaRegistry()",
		`func generatedSchemaRegistry() map[string]schemaruntime.Schema`,
		`"Payload": schemaruntime.Schema{Name:"Payload"`,
	} {
		if !strings.Contains(generatedProgramSource(program, strings.Repeat("d", 64)), want) {
			t.Fatalf("generated schema.validate source lacks %q", want)
		}
	}
}

func TestGenerateKernelProgramIgnoresDirectiveLikeTextInOpaqueGoBlocks(t *testing.T) {
	const source = "@schema Payload {\n" +
		"  Name string `json:\"name\"`\n" +
		"}\n" +
		"@go action echoPayload\n" +
		"import \"context\"\n\n" +
		"func EchoPayload(ctx context.Context, input Payload) (Payload, error) {\n" +
		"  _ = `\n" +
		"@notadirective\n" +
		"@include \"missing.nflow\"\n" +
		"`\n" +
		"  return input, nil\n" +
		"}\n" +
		"@end\n" +
		"{ name: \"Ada\" } -> go.echoPayload"
	compiled := compileCodegenSource(t, source)
	if _, err := generateKernelProgram(source, compiled, "opaque-go.nflow"); err != nil {
		t.Fatalf("generateKernelProgram treated directive-like text inside @go body as Flow directives: %v", err)
	}
}

func TestGenerateKernelProgramRejectsExplicitProjectionRequirement(t *testing.T) {
	const source = "@require projection\nruntime.noop"
	compiled := compileCodegenSource(t, "runtime.noop")
	compiled.Meta["require"] = []flowrequire.Requirement{{Import: "projection"}}
	_, err := generateKernelProgram(source, compiled, "codegen.nflow")
	if err == nil || !strings.Contains(err.Error(), "explicit @require \"projection\"") {
		t.Fatalf("generateKernelProgram error = %v, want explicit projection requirement rejection", err)
	}
}

func TestValidateGeneratedAtomAllowsTypedSchemaAndRejectsUnsupportedMetadata(t *testing.T) {
	if err := validateGeneratedAtom(&compiler.Atom{
		Name:      "runtime.noop",
		ArgSchema: []compiler.ArgFieldSpec{{Name: "value", Kind: compiler.ArgString}},
	}); err != nil {
		t.Fatalf("validateGeneratedAtom() rejected compile-time typed schema: %v", err)
	}
	typedAtom := &compiler.Atom{
		Name:        "runtime.noop",
		Params:      map[string]string{"value": "policy.count"},
		ParamValues: map[string]any{"value": int(4)},
	}
	if err := validateGeneratedAtom(typedAtom); err != nil {
		t.Fatalf("validateGeneratedAtom() rejected supported native symbol parameters: %v", err)
	}
	actionSource, _, _, err := generatedActionExpression(typedAtom, "symbols.nflow")
	if err != nil {
		t.Fatalf("generatedActionExpression() rejected native symbol parameters: %v", err)
	}
	if !strings.Contains(actionSource, `request["value"] = int(4)`) {
		t.Fatalf("native symbol parameter was not emitted as int: %s", actionSource)
	}
	for _, test := range []struct {
		name      string
		atom      *compiler.Atom
		wantError string
	}{
		{
			name:      "projection validation",
			atom:      &compiler.Atom{Name: "runtime.noop", ProjectionValidated: true},
			wantError: "projection validation metadata",
		},
		{
			name:      "projection runtime action",
			atom:      &compiler.Atom{Name: "projection.convert"},
			wantError: "projection runtime actions",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateGeneratedAtom(test.atom); err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("validateGeneratedAtom() error = %v, want substring %q", err, test.wantError)
			}
		})
	}
}

func TestGenerateKernelProgramRejectsUnsupportedSymbolsMetadataAtDirectivePosition(t *testing.T) {
	const source = "@symbols policy { ready }\nruntime.noop"
	compiled := compileCodegenSource(t, source)
	compiled.Meta["symbols"] = map[string]compiler.SymbolNamespace{
		"policy": {Name: "policy", Symbols: map[string]any{"ready": 42}},
	}
	_, err := generateKernelProgram(source, compiled, "unsupported-symbol.nflow")
	if err == nil || !strings.Contains(err.Error(), "outside the supported string and typed-scalar subset") {
		t.Fatalf("generateKernelProgram error = %v, want unsupported symbol value rejection", err)
	}
	position, ok := compiler.PositionOf(err)
	if !ok || position != (compiler.Position{File: "unsupported-symbol.nflow", Line: 1, Col: 1}) {
		t.Fatalf("error position = %#v, found %t; want unsupported-symbol.nflow:1:1", position, ok)
	}
}

func prepareCodegenFiles(t *testing.T, rootSource string, files map[string]string) (runner.Config, *compiler.PreparedSource, string) {
	t.Helper()
	workDir := t.TempDir()
	rootPath := filepath.Join(workDir, "root.nflow")
	for name, source := range files {
		path := filepath.Join(workDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("create source directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatalf("write source file %q: %v", name, err)
		}
	}
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), cfg, rootSource, rootPath)
	if err != nil {
		t.Fatalf("preflight include source: %v", err)
	}
	return cfg, prepared, rootPath
}

func compileCodegenFiles(t *testing.T, rootSource string, files map[string]string) (compiled runner.Compilation, rootPath string) {
	t.Helper()
	cfg, prepared, rootPath := prepareCodegenFiles(t, rootSource, files)
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("compile include source for precompiled generation: %v", err)
	}
	return compiled, rootPath
}

func TestGenerateKernelProgramIncludesLocalSymbolModulesInBuildIdentity(t *testing.T) {
	const rootSource = `@symbols policy { role: "root" }
@include "child.nflow" AS included
runtime.noop(value: {root: policy.role, child: included.policy.role, attempts: included.policy.attempts})`
	const childSource = `@symbols policy {
  role: "child-one"
  attempts: int = 3
}`
	compile := func(child string) (runner.Compilation, generatedKernelProgram, string) {
		compiled, rootPath := compileCodegenFiles(t, rootSource, map[string]string{"child.nflow": child})
		program, err := generateKernelProgram(rootSource, compiled, "root.nflow")
		if err != nil {
			t.Fatalf("generateKernelProgram: %v", err)
		}
		return compiled, program, rootPath
	}
	compiledFirst, first, firstRoot := compile(childSource)
	_, sameContent, _ := compile(childSource)
	_, changedContent, _ := compile(strings.Replace(childSource, "child-one", "child-two", 1))
	if first.sourceHash == "" || first.sourceHash != sameContent.sourceHash {
		t.Fatalf("identical include sources in different directories should have identical non-empty build identity: %q vs %q", first.sourceHash, sameContent.sourceHash)
	}
	if first.sourceHash == changedContent.sourceHash {
		t.Fatal("changing included child source did not change the generated build identity")
	}
	if strings.Contains(first.graphSource, childSource) || strings.Contains(generatedProgramSource(first, strings.Repeat("e", 64)), childSource) {
		t.Fatal("generated program embeds the included .nflow source text")
	}
	if strings.Contains(generatedProgramSource(first, strings.Repeat("e", 64)), filepath.Dir(firstRoot)) {
		t.Fatal("generated program leaks the host path of an included child source")
	}
	_, rootHash := compiledFirst.SourceIdentity()
	if first.sourceHash == rootHash {
		t.Fatal("generated build identity did not incorporate included child source and namespace edge")
	}
	for _, want := range []string{`"included"`, `"policy"`, `"child-one"`, `compiler.TypedSymbolValue{Type:"int",Value:int(3)}`} {
		if !strings.Contains(first.graphSource, want) {
			t.Errorf("generated symbol metadata lacks %q:\n%s", want, first.graphSource)
		}
	}
}

func TestGenerateKernelProgramRejectsUnsupportedIncludedChildConstructsAtChildPosition(t *testing.T) {
	const rootSource = "@include \"child.nflow\" AS child\nruntime.noop"
	for _, test := range []struct {
		name       string
		root       string
		files      map[string]string
		wantError  string
		childFile  string
		wantLine   int
		wantColumn int
	}{
		{
			name:       "executable body",
			root:       "@include \"child.nflow\" AS child",
			files:      map[string]string{"child.nflow": "@symbols policy { role: \"child\" }\nruntime.noop"},
			wantError:  "executable child Flow bodies are unsupported",
			childFile:  "child.nflow",
			wantLine:   2,
			wantColumn: 1,
		},
		{
			name:       "child @assert",
			files:      map[string]string{"child.nflow": "@assert: true"},
			wantError:  "@assert is unsupported there",
			childFile:  "child.nflow",
			wantLine:   1,
			wantColumn: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := rootSource
			if test.root != "" {
				root = test.root
			}
			compiled, rootPath := compileCodegenFiles(t, root, test.files)
			_, err := generateKernelProgram(root, compiled, "root.nflow")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("generateKernelProgram error = %v, want substring %q", err, test.wantError)
			}
			position, ok := compiler.PositionOf(err)
			wantFile := filepath.Join(filepath.Dir(rootPath), test.childFile)
			if !ok || position.File != wantFile || position.Line != test.wantLine || position.Col != test.wantColumn {
				t.Fatalf("error position = %#v, found %t; want %s:%d:%d", position, ok, wantFile, test.wantLine, test.wantColumn)
			}
		})
	}
}

func TestGenerateKernelProgramDoesNotLowerUnusedGoActionSchemas(t *testing.T) {
	for _, test := range []struct {
		name  string
		root  string
		files map[string]string
	}{
		{
			name: "pointer field in Go-action schema",
			root: "@schema Input {\n  Count *int `json:\"count\"`\n}\n" +
				"@schema Output {\n  Count int `json:\"count\"`\n}\n" +
				"@go action readCount\nimport \"context\"\n\n" +
				"func ReadCount(ctx context.Context, input Input) (Output, error) {\n" +
				"  if input.Count == nil { return Output{}, nil }\n" +
				"  return Output{Count: *input.Count}, nil\n}\n@end\n" +
				"{ count: 4 } -> go.readCount",
		},
		{
			name:  "directly included nested schema field",
			root:  "@include \"child.nflow\" AS memory\n\n@schema InspectRequest {\n  Profile! memory.Profile `json:\"profile\" validate:\"required\"`\n}\n@schema InspectResponse {\n  City! string `json:\"city\" validate:\"required\"`\n}\n@go action inspectProfileCity\nimport \"context\"\n\nfunc InspectProfileCity(ctx context.Context, input InspectRequest) (InspectResponse, error) {\n  return InspectResponse{City: input.Profile.Name}, nil\n}\n@end\n\ngo.inspectProfileCity\n",
			files: map[string]string{"child.nflow": "@schema Profile {\n  Name! string `json:\"name\" validate:\"required\"`\n}"},
		},
		{
			name:  "unused included schema map field",
			root:  "@include \"child.nflow\" AS child\nruntime.noop",
			files: map[string]string{"child.nflow": "@schema Records {\nItems map[string]string\n}"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			compiled, _ := compileCodegenFiles(t, test.root, test.files)
			if _, err := generateKernelProgram(test.root, compiled, "root.nflow"); err != nil {
				t.Fatalf("generateKernelProgram rejected an unused Go-action schema: %v", err)
			}
		})
	}
}

func TestGenerateKernelProgramSupportsIncludedDescriptionAndFunc(t *testing.T) {
	const root = "@include \"child.nflow\" AS child\nruntime.noop"
	files := map[string]string{
		"child.nflow": "@description \"child metadata\"\n@func rules.double(value int) int = value * 2\n",
	}
	compiled, _ := compileCodegenFiles(t, root, files)
	if _, err := generateKernelProgram(root, compiled, "root.nflow"); err != nil {
		t.Fatalf("generateKernelProgram rejected included @description/@func: %v", err)
	}
}

func TestGenerateKernelProgramPrefixesImportedPipelineLocalFunctions(t *testing.T) {
	const root = "@include \"child.nflow\" AS child\n{ value: 1 } -> child.pipeline.compute"
	files := map[string]string{
		"child.nflow": "@func math.double(value int) int = value * 2\n" +
			"@pipeline compute\n" +
			"  { text: f\"value ${math.double(2)}\", decoded: fromJSON(\"{\\\"value\\\":1}\").value }\n" +
			"@end\n",
	}
	compiled, _ := compileCodegenFiles(t, root, files)
	if _, err := generateKernelProgram(root, compiled, "root.nflow"); err != nil {
		t.Fatalf("generateKernelProgram rejected imported pipeline-local @func call: %v", err)
	}
}

func TestBuildGeneratedMainIsValidAndDoesNotEmbedFlowSource(t *testing.T) {
	mainSource, err := buildGeneratedMain(nil, nil, "codegen.nflow", false)
	if err != nil {
		t.Fatalf("buildGeneratedMain: %v", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", mainSource, parser.AllErrors); err != nil {
		t.Fatalf("generated main Go is not syntactically valid: %v\n%s", err, mainSource)
	}
	for _, forbidden := range []string{"workflow.nflow", "runner.RunSource(ctx", "var embedded string"} {
		if strings.Contains(mainSource, forbidden) {
			t.Errorf("generated main contains source-embedded runtime component %q", forbidden)
		}
	}
	if !strings.Contains(mainSource, "buildGeneratedProgram(cfg)") || !strings.Contains(mainSource, "runner.RunGeneratedProgram(ctx, cfg, generatedProgram, payload, opts)") {
		t.Fatal("generated main does not call RunGeneratedProgram")
	}
}
