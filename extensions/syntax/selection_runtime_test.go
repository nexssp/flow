package syntax_test

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	syntaxext "github.com/nexssp/flow/extensions/syntax"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestSelectionBindingFixtures(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	for _, name := range []string{
		"selection_binding.nflow",
		"selection_strict_output.nflow",
	} {
		t.Run(name, func(t *testing.T) {
			fixture, err := fs.ReadFile(syntaxext.Bundle(nil).Fixtures, "nflows/"+name)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			if _, err := runner.Execute(t.Context(), cfg, string(fixture), name, nil); err != nil {
				t.Fatalf("execute selection fixture: %v", err)
			}
		})
	}
}

func TestSelectionBindingCompileErrorFixtures(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	for _, name := range []string{
		"selection_unknown_field.nflow",
		"selection_typo_field.nflow",
	} {
		t.Run(name, func(t *testing.T) {
			fixture, err := fs.ReadFile(syntaxext.Bundle(nil).Fixtures, "nflows/"+name)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			want := expectedIfCompileError(t, string(fixture))
			_, err = runner.Compile(t.Context(), cfg, string(fixture), name)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("compile error = %v, want diagnostic containing %q", err, want)
			}
		})
	}
}

// TestSelectionStrictOutputBlockedWithoutSelection pins the strict-!
// contract: without a selection the extra fields are a loud compile error
// under strict types; with the selection the same pipeline compiles.
func TestSelectionStrictOutputBlockedWithoutSelection(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	const header = "@require schema\n@schema SelectionBlockedResult {\n  payment_id! string\n  status! string\n}\n"
	blocked := header + "@pipeline charge_blocked(): !SelectionBlockedResult {\n  { id: \"p1\", status: \"ok\", secret_extra: \"x\" } as payment\n}\npipeline.charge_blocked\n"
	allowed := header + "@pipeline charge_allowed(): !SelectionBlockedResult {\n  { id: \"p1\", status: \"ok\", secret_extra: \"x\" } as payment {payment_id: id, status}\n}\npipeline.charge_allowed\n"
	strictCtx := compiler.WithStrictTypesContext(t.Context())
	if _, err := runner.Compile(strictCtx, cfg, blocked, "selection_strict_blocked.nflow"); err == nil || !strings.Contains(err.Error(), "unknown argument(s): id, secret_extra") {
		t.Fatalf("blocked compile error = %v, want unknown argument(s): id, secret_extra", err)
	}
	if _, err := runner.Compile(strictCtx, cfg, allowed, "selection_strict_allowed.nflow"); err != nil {
		t.Fatalf("allowed compile error = %v, want nil", err)
	}
}

// TestSelectionNewlineBeforeProjectionIsNotASelection pins review item #2:
// a projection on the line after `as name` must stay a projection, while a
// same-line `{...}` remains a selection block.
func TestSelectionNewlineBeforeProjectionIsNotASelection(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: \"p1\", status: \"ok\" } as payment\n  -> { payment_id: payment.id, status: payment.status }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "selection_newline.nflow", nil)
	if err != nil {
		t.Fatalf("execute newline projection: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok || output["payment_id"] != "p1" || output["status"] != "ok" {
		t.Fatalf("output = %#v, want payment_id p1 and status ok", execution.Output)
	}
}

// TestSelectionDownstreamDroppedFieldIsCompileError pins the documented
// contract: referencing a field dropped by selection fails compilation.
func TestSelectionDownstreamDroppedFieldIsCompileError(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { id: \"p1\", status: \"ok\", secret_extra: \"x\" } as payment {payment_id: id, status}\n  -> { secret: payment.secret_extra }\n}\npipeline.p\n"
	if _, err := runner.Compile(t.Context(), cfg, source, "selection_dropped.nflow"); err == nil {
		t.Fatal("compile succeeded; want error for dropped field payment.secret_extra")
	}
}

// TestSelectionDynamicMissingFieldRuntimeError pins the dynamic-result
// runtime error through .nflow execution (not only the unit-level plan).
// The producer is the untyped top-level input (`{...}` passthrough of the
// execution payload), whose shape is not statically known, so compilation
// succeeds and the failure must come from SelectionPlan.Apply at runtime.
func TestSelectionDynamicMissingFieldRuntimeError(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  . as payment {customer_id}\n}\npipeline.p\n"
	if _, err := runner.Compile(t.Context(), cfg, source, "selection_dynamic_missing.nflow"); err != nil {
		t.Fatalf("compile dynamic selection: %v (want success; shape is dynamic)", err)
	}
	_, err = runner.Execute(t.Context(), cfg, source, "selection_dynamic_missing.nflow", map[string]any{"id": "p1", "status": "ok"})
	if err == nil || !strings.Contains(err.Error(), `"customer_id"`) {
		t.Fatalf("execute error = %v, want runtime error naming customer_id", err)
	}
	if !strings.Contains(err.Error(), "does not exist on the step result") {
		t.Fatalf("execute error = %v, want the runtime Apply diagnostic (not a compile error)", err)
	}
}

// TestZeroValueLiteralExecutesWithSelection pins round-3 verify-2: literal
// object fields carry a synthesized validate:"required" tag for
// FieldContract.Required derivation only. That tag must never reach a
// zero-value-rejecting validator — {ok:false}, {count:0}, {name:""} and
// {items:[]} must execute, including through a selection binding.
func TestZeroValueLiteralExecutesWithSelection(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.SelftestBundles())
	if err != nil {
		t.Fatalf("build self-test config: %v", err)
	}
	source := "@pipeline p {\n  { ok: false, count: 0, name: \"\", items: [] } as slim {ok, count, name, items}\n  -> { ok: slim.ok, count: slim.count, name: slim.name, items: slim.items }\n}\npipeline.p\n"
	execution, err := runner.Execute(t.Context(), cfg, source, "selection_zero_values.nflow", nil)
	if err != nil {
		t.Fatalf("execute zero-value literal with selection: %v", err)
	}
	output, ok := execution.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want map[string]any", execution.Output)
	}
	if output["ok"] != false || output["count"] != 0 || output["name"] != "" {
		t.Fatalf("output = %#v, want ok=false count=0 name=\"\"", output)
	}
	items, ok := output["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("items = %#v, want empty array", output["items"])
	}
}
