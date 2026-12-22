package funcs_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/assert"
	"github.com/nexssp/flow/extensions/description"
	funcext "github.com/nexssp/flow/extensions/func"
	"github.com/nexssp/flow/extensions/include"
	"github.com/nexssp/flow/extensions/loop"
	macroext "github.com/nexssp/flow/extensions/macros"
	"github.com/nexssp/flow/extensions/match"
	"github.com/nexssp/flow/extensions/on_error"
	"github.com/nexssp/flow/extensions/pipeline"
	"github.com/nexssp/flow/extensions/projection"
	"github.com/nexssp/flow/extensions/runtime"
	"github.com/nexssp/flow/extensions/schema"
	"github.com/nexssp/flow/extensions/syntax"
	"github.com/nexssp/flow/runner"
)

func nativeConfig(t *testing.T) runner.Config {
	t.Helper()
	cfg, err := runner.BuildConfig([]compiler.Bundle{
		assert.Bundle(nil),
		description.Bundle(nil),
		funcext.Bundle(nil),
		include.Bundle(nil),
		loop.Bundle(nil),
		macroext.Bundle(nil),
		match.Bundle(nil),
		on_error.Bundle(nil),
		pipeline.Bundle(nil),
		projection.Bundle(nil),
		runtime.Bundle(nil),
		schema.Bundle(nil),
		syntax.Bundle(nil),
	})
	if err != nil {
		t.Fatalf("build native config: %v", err)
	}
	return cfg
}

func TestFuncPracticalExamples(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	cases := []struct {
		name  string
		input map[string]any
		want  map[string]any
	}{
		{
			name:  "order_pricing.nflow",
			input: map[string]any{"quantity": 3, "unit_price_minor": 1299, "customer_tier": "gold", "tax_rate_percent": 8},
			want:  map[string]any{"subtotal_minor": 3897, "discount_minor": 389, "tax_minor": 280, "total_minor": 3788},
		},
		{
			name:  "shipping_quote.nflow",
			input: map[string]any{"subtotal_minor": 7000, "destination": "domestic"},
			want:  map[string]any{"free_shipping": true, "shipping_minor": 0},
		},
		{
			name:  "refund_eligibility.nflow",
			input: map[string]any{"days_since_purchase": 20, "item_returned": true, "final_sale": false},
			want:  map[string]any{"refund_eligible": true},
		},
		{
			name:  "invoice_status.nflow",
			input: map[string]any{"is_paid": false, "days_until_due": -2},
			want:  map[string]any{"status": "overdue"},
		},
		{
			name:  "support_priority.nflow",
			input: map[string]any{"impact": 5, "production_down": true},
			want:  map[string]any{"priority": "P1", "response_minutes": 15},
		},
		{
			name:  "multi_statement.nflow",
			input: map[string]any{"subtotal_minor": 1250, "discount_minor": 50, "tax_rate_percent": 10},
			want:  map[string]any{"total_minor": 1320},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			source, err := fs.ReadFile(funcext.Bundle(nil).Fixtures, "nflows/"+test.name)
			if err != nil {
				t.Fatalf("read example: %v", err)
			}
			for _, input := range []map[string]any{test.input, nil} {
				execution, err := runner.Execute(t.Context(), cfg, string(source), filepath.Join(t.TempDir(), test.name), input)
				if err != nil {
					t.Fatalf("execute example with input %#v: %v", input, err)
				}
				result, ok := execution.Output.(map[string]any)
				if !ok {
					t.Fatalf("output = %T (%#v), want map[string]any", execution.Output, execution.Output)
				}
				for key, want := range test.want {
					if got := result[key]; got != want {
						t.Errorf("with input %#v, %s = %#v, want %#v", input, key, got, want)
					}
				}
			}
		})
	}
}

func TestFuncSupportsForwardReferencesAndNestedCalls(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	source := `@func commerce.totalFee(subtotal int) int = commerce.baseFee(subtotal) + 5
@func commerce.baseFee(subtotal int) int = subtotal / 100
{ fee: commerce.totalFee(.subtotal) }`
	execution, err := runner.Execute(t.Context(), cfg, source, "forward-functions.nflow", map[string]any{"subtotal": 3000})
	if err != nil {
		t.Fatalf("execute forward-reference functions: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %T (%#v), want map[string]any", execution.Output, execution.Output)
	}
	if got, want := result["fee"], 35; got != want {
		t.Errorf("fee = %#v (%T), want %d", got, got, want)
	}
}

func TestFuncSupportsArraysAndObjects(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	source := `
@func collections.appendLine(lines []string, event map[string]any) string {
  let kept = reverse(take(reverse(lines), 2));
  join(concat(kept, [replace(toJSON(event), "\n", " ")]), "\n")
}
@func collections.eventName(event map[string] any) string = string(event["app"] ?? "")
@func collections.sum(values [] int) int = sum(values)
@func collections.firstTwo(values []int) []int = take(values, 2)
@func collections.snapshot(event map[string]any) map[string]any = event
@func collections.describe(value any) string = string(value)
{
  text: collections.appendLine(.lines, .event),
  app: collections.eventName(.event),
  total: collections.sum(.values),
  first_two: collections.firstTwo(.values),
  snapshot: collections.snapshot(.event),
  described: collections.describe(.event)
}
`
	execution, err := runner.Execute(t.Context(), cfg, source, "collection-functions.nflow", map[string]any{
		"lines":  []any{"one", "two", "three"},
		"event":  map[string]any{"app": "nex", "seq": 4},
		"values": []any{2, 4, 6},
	})
	if err != nil {
		t.Fatalf("execute collection helpers: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %T (%#v), want map[string]any", execution.Output, execution.Output)
	}
	if got, want := result["text"], "two\nthree\n{   \"app\": \"nex\",   \"seq\": 4 }"; got != want {
		t.Errorf("text = %#v, want %#v", got, want)
	}
	if got := result["app"]; got != "nex" {
		t.Errorf("app = %#v, want nex", got)
	}
	if got := fmt.Sprint(result["total"]); got != "12" {
		t.Errorf("total = %#v, want 12", result["total"])
	}
	if got := fmt.Sprint(result["first_two"]); got != "[2 4]" {
		t.Errorf("first_two = %#v, want [2 4]", result["first_two"])
	}
	snapshot, ok := result["snapshot"].(map[string]any)
	if !ok || snapshot["app"] != "nex" || snapshot["seq"] != 4 {
		t.Errorf("snapshot = %#v, want event object", result["snapshot"])
	}
	if got := result["described"]; got == nil || got == "" {
		t.Errorf("described = %#v, want stringified event", got)
	}

	strictCfg := cfg
	strictCfg.CompileOpts = append(append([]compiler.CompileOption(nil), cfg.CompileOpts...), compiler.WithStrictTypes())
	strictSource := `
@schema CollectionsInput {
  lines! []string
  event! map[string]any
}
@schema CollectionsResult {
  lines! []string
  event! map[string]any
}
@func collections.sameLines(lines []string) []string = lines
@func collections.sameEvent(event map[string]any) map[string]any = event
@pipeline collections_roundtrip(req: CollectionsInput): !CollectionsResult
  { lines: collections.sameLines(req.lines), event: collections.sameEvent(req.event) }
@end
pipeline.collections_roundtrip
`
	if _, err := runner.Compile(t.Context(), strictCfg, strictSource, "collection-functions-strict.nflow"); err != nil {
		t.Fatalf("strict compile of collection function results: %v", err)
	}
}

func TestExpressionMemoryBudgetAppliesToProjectionsAndNestedFunctions(t *testing.T) {
	t.Parallel()
	items := strings.TrimSuffix(strings.Repeat("1,", 1000), ",")
	largeMap := "len(map([" + items + "], #))"
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "projection",
			source: `{ count: ` + largeMap + ` }`,
		},
		{
			name:   "nested @func",
			source: "@func list.count() int = " + largeMap + "\n{ count: list.count() }",
		},
		{
			name:   "two-level @func-to-@func",
			source: "@func list.count() int = list.countInner()\n@func list.countInner() int = " + largeMap + "\n{ count: list.count() }",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cfg := nativeConfig(t)
			compiled, err := runner.Compile(t.Context(), cfg, test.source, "expression-budget.nflow")
			if err != nil {
				t.Fatalf("compile: %v", err)
			}

			if _, err := runner.ExecuteCompiled(t.Context(), cfg, compiled, test.source, "expression-budget.nflow", nil); err != nil {
				t.Fatalf("default budget should allow the expression: %v", err)
			}

			cfg.ExpressionMemoryBudget = 100
			_, err = runner.ExecuteCompiled(t.Context(), cfg, compiled, test.source, "expression-budget.nflow", nil)
			if err == nil || !strings.Contains(err.Error(), "memory budget exceeded") {
				t.Fatalf("low configured budget error = %v, want memory budget exceeded", err)
			}
		})
	}
}

func TestExpressionMemoryBudgetAllowsReportedStringReductions(t *testing.T) {
	cases := []struct {
		name       string
		totalBytes int
		blockCount int
	}{
		{name: "ky about 1.3 MiB across 113 files", totalBytes: 1_363_149, blockCount: 113},
		{name: "monolog about 1.2 MiB across 264 files", totalBytes: 1_258_291, blockCount: 264},
	}
	const source = `{ content: reduce(.blocks, #acc + #, ""), items: len(.blocks) }`

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			blocks := make([]any, test.blockCount)
			var want strings.Builder
			want.Grow(test.totalBytes)
			baseSize, remainder := test.totalBytes/test.blockCount, test.totalBytes%test.blockCount
			for i := range blocks {
				size := baseSize
				if i < remainder {
					size++
				}
				block := strings.Repeat("x", size)
				blocks[i] = block
				want.WriteString(block)
			}

			cfg := nativeConfig(t)
			execution, err := runner.Execute(t.Context(), cfg, source, "expression-budget-large-string.nflow", map[string]any{"blocks": blocks})
			if err != nil {
				t.Fatalf("default budget rejected reported string reduction: %v", err)
			}
			output, ok := execution.Output.(map[string]any)
			if !ok {
				t.Fatalf("output = %T, want map[string]any", execution.Output)
			}
			content, ok := output["content"].(string)
			if !ok {
				t.Fatalf("content = %T, want string", output["content"])
			}
			if content != want.String() {
				t.Fatalf("content bytes = %d, want exact %d-byte concatenation", len(content), want.Len())
			}
			if items, ok := output["items"].(int); !ok || items != test.blockCount {
				t.Fatalf("items = %T (%v), want %d", output["items"], output["items"], test.blockCount)
			}
		})
	}
}

func TestFuncSupportsMultilineAndInlineBracedBodies(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	source := `@func pricing.discountMinor(subtotal int, tier string) int {
	  tier == "gold"
	    ? subtotal / 10
	    : (tier == "silver" ? subtotal / 20 : 0)
	}
@func pricing.double(value int) int { value * 2 }
@func text.closeBrace() string { "}" }
{ discount: pricing.discountMinor(.subtotal, .tier), doubled: pricing.double(.subtotal), marker: text.closeBrace() }`
	execution, err := runner.Execute(t.Context(), cfg, source, "braced-functions.nflow", map[string]any{"subtotal": 12000, "tier": "gold"})
	if err != nil {
		t.Fatalf("execute braced functions: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %T (%#v), want map[string]any", execution.Output, execution.Output)
	}
	for key, want := range map[string]any{"discount": 1200, "doubled": 24000, "marker": "}"} {
		if got := result[key]; got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}

func TestFuncImportsComposeNamespacesAcrossNestedIncludes(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	root := t.TempDir()
	writeSource(t, root, "math.nflow", `@func math.double(value int) int = value * 2`)
	writeSource(t, root, "shipping.nflow", `@include "./math.nflow" AS shared
@func commerce.shippingFee(amount int) int = shared.math.double(amount) + 1`)

	source := `@include "./shipping.nflow" AS pricing
{ amount: .amount, category: match(.amount) { >= pricing.commerce.shippingFee(20) -> "high", _ -> "low" } }
@assert: pricing.commerce.shippingFee(result.amount) == 85`
	mainPath := filepath.Join(root, "main.nflow")
	execution, err := runner.Execute(t.Context(), cfg, source, mainPath, map[string]any{"amount": 42})
	if err != nil {
		t.Fatalf("execute imported-function condition: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok || result["category"] != "high" {
		t.Fatalf("output = %#v, want category high", execution.Output)
	}
	failures := runner.EvaluateAssertionsContextWithExpressionCompiler(
		t.Context(), execution.Output, []string{"pricing.commerce.shippingFee(result.amount) == 85"}, nil,
		compiler.ExpressionCompilerFromMeta(execution.Meta),
	)
	if len(failures) != 0 {
		t.Fatalf("imported function assertion failures: %v", failures)
	}

	argumentSource := `@include "./shipping.nflow" AS pricing
{ shipping: pricing.commerce.shippingFee(.amount) }`
	argumentExecution, err := runner.Execute(t.Context(), cfg, argumentSource, mainPath, map[string]any{"amount": 21})
	if err != nil {
		t.Fatalf("execute imported function in argument map: %v", err)
	}
	argumentResult, ok := argumentExecution.Output.(map[string]any)
	if !ok || argumentResult["shipping"] != 43 {
		t.Fatalf("argument-map output = %#v, want shipping 43", argumentExecution.Output)
	}
}

func writeSource(t *testing.T, root, name, source string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestFuncWorksInsideImportedTypedMacroExpression(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	root := t.TempDir()
	writeSource(t, root, "billing.nflow", `@func commerce.taxMinor(subtotal int) int = subtotal / 10
	@macro passthrough(expression: Expr) {
	  { value: $expression }
	}`)

	source := `@include "./billing.nflow" AS billing
	billing.@passthrough(billing.commerce.taxMinor(120))`
	execution, err := runner.Execute(t.Context(), cfg, source, filepath.Join(root, "main.nflow"), nil)
	if err != nil {
		t.Fatalf("execute imported typed macro with imported function: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok || result["value"] != 12 {
		t.Fatalf("output = %#v, want value 12", execution.Output)
	}
}

func TestFuncRuntimeIsSourceLocalAndSafeForConcurrentReuse(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	compile := func(source, name string) action.AnyAction {
		t.Helper()
		compiled, err := runner.Compile(t.Context(), cfg, source, name)
		if err != nil {
			t.Fatalf("compile %s: %v", name, err)
		}
		return compiled.Program
	}
	first := compile("@func local.value() int = 1\n{ value: local.value() }", "first-local-func.nflow")
	second := compile("@func local.value() int = 2\n{ value: local.value() }", "second-local-func.nflow")

	for _, test := range []struct {
		name string
		prog action.AnyAction
		want int
	}{
		{name: "first", prog: first, want: 1},
		{name: "second", prog: second, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			for range 8 {
				var wg sync.WaitGroup
				for range 4 {
					wg.Go(func() {
						output, err := action.InvokeAny(t.Context(), test.prog, nil)
						if err != nil {
							t.Errorf("invoke: %v", err)
							return
						}
						values, ok := output.(map[string]any)
						if !ok || values["value"] != test.want {
							t.Errorf("output = %#v, want value %d", output, test.want)
						}
					})
				}
				wg.Wait()
			}
		})
	}
}

func TestFuncCompileDiagnostics(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	cases := []struct {
		name     string
		src      string
		want     string
		wantLine int
	}{
		{
			name: "unsupported parameter type",
			src:  "@func commerce.bad(value map[int]string) int = 1\n{ value: commerce.bad(1) }",
			want: "unsupported parameter type",
		},
		{
			name: "bad result expression",
			src:  "@func commerce.bad(value int) string = value + 1\n{ value: commerce.bad(1) }",
			want: "@func commerce.bad",
		},
		{
			name: "unknown body variable",
			src:  "@func commerce.bad(value int) int = value + mystery\n{ value: commerce.bad(1) }",
			want: "@func commerce.bad",
		},
		{
			name: "recursion",
			src:  "@func commerce.loop(value int) int = commerce.loop(value)\n{ value: commerce.loop(1) }",
			want: "recursive function cycle",
		},
		{
			name:     "wrong arity",
			src:      "@func commerce.add(left int, right int) int = left + right\n{ value: commerce.add(1) }",
			want:     "argument",
			wantLine: 2,
		},
		{
			name:     "wrong argument type",
			src:      "@func commerce.add(left int, right int) int = left + right\n{ value: commerce.add(\"1\", 2) }",
			want:     "argument",
			wantLine: 2,
		},
		{
			name: "nondeterministic builtin",
			src:  "@func commerce.clock() int = int(now())\n{ value: commerce.clock() }",
			want: "now",
		},
		{
			name: "unclosed braced body",
			src:  "@func commerce.bad(value int) int {\n  value + 1\n",
			want: "unclosed function body",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := runner.Compile(t.Context(), cfg, test.src, "invalid-function.nflow")
			if err == nil {
				t.Fatal("compile succeeded; expected a diagnostic")
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(test.want)) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
			wantLine := test.wantLine
			if wantLine == 0 {
				wantLine = 1
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("invalid-function.nflow:%d:", wantLine)) {
				t.Errorf("diagnostic lost declaration location: %v", err)
			}
		})
	}
}

func TestFuncIntParameterAcceptsIntegralJSONNumbersOnly(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	source := "@func local.twice(value int) int = value * 2\n{ value: local.twice(.value) }"
	valid, err := runner.Execute(t.Context(), cfg, source, "numeric-function.nflow", map[string]any{"value": float64(21)})
	if err != nil {
		t.Fatalf("execute with integral JSON number: %v", err)
	}
	values, ok := valid.Output.(map[string]any)
	if !ok || values["value"] != 42 {
		t.Fatalf("output = %#v, want value 42", valid.Output)
	}
	_, err = runner.Execute(t.Context(), cfg, source, "fractional-function.nflow", map[string]any{"value": 21.5})
	if err == nil || !strings.Contains(err.Error(), `parameter "value"`) {
		t.Fatalf("fractional input error = %v, want integer parameter diagnostic", err)
	}
}

func TestFuncRejectsDuplicateDeclarationsAndCrossSourceShadowing(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	duplicate := "@func commerce.value() int = 1\n@func commerce.value() int = 2\n{ value: commerce.value() }"
	if _, err := runner.Compile(t.Context(), cfg, duplicate, "duplicate-func.nflow"); err == nil || !strings.Contains(err.Error(), "duplicate declaration") {
		t.Fatalf("duplicate function error = %v, want duplicate declaration", err)
	}

	inherited := "@func commerce.value() int = 1\n@pipeline child\n  @func commerce.value() int = 2\n  { value: commerce.value() }\n@end\n{} -> pipeline.child"
	if _, err := runner.Compile(t.Context(), cfg, inherited, "shadowed-func.nflow"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("inherited duplicate function error = %v, want duplicate", err)
	}
}

func TestFuncBracedBodyIgnoresBracesInsideComments(t *testing.T) {
	t.Parallel()
	cfg := nativeConfig(t)
	source := `@func math.lineComment() int {
  40 + 2 // } this brace is part of a comment
}
@func math.blockComment() int {
  40 /* } this brace is part of a comment */ + 2
}
{ line: math.lineComment(), block: math.blockComment() }`
	execution, err := runner.Execute(t.Context(), cfg, source, "function-comment-braces.nflow", nil)
	if err != nil {
		t.Fatalf("execute functions with comment braces: %v", err)
	}
	result, ok := execution.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %T (%#v), want map[string]any", execution.Output, execution.Output)
	}
	for key, want := range map[string]any{"line": 42, "block": 42} {
		if got := result[key]; got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
}
