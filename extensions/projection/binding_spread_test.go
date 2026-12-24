package projection_test

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	projectionext "github.com/nexssp/flow/extensions/projection"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestProjectionBindingAndInputSpreadFixture(t *testing.T) {
	t.Parallel()

	source, err := fs.ReadFile(projectionext.Bundle(nil).Fixtures, "nflows/binding_spread.nflow")
	ktest.RequireNoError(t, err)
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)
	execution, err := runner.Execute(t.Context(), cfg, string(source), "binding_spread.nflow", nil)
	ktest.RequireNoError(t, err)
	for _, expression := range []string{
		`result.binding.a == 1`,
		`result.binding.b == 2`,
		`result.binding.nested.x == 10`,
		`result.nested_binding.x == 10`,
		`result.local_binding.a == 1`,
		`result.local_binding.local_flag == true`,
		`result.local_flag == "local"`,
		`result.original.marker == "original"`,
		`result.original.original_only == true`,
		`result.original.a == 999`,
		`result.current_ctx_a == 999`,
		`result.marker == "current"`,
		`result.c == 3`,
		`len(result.rows) == 2`,
		`result.rows[0].items[0] == "p"`,
		`result.rows[0].item == "p"`,
		`result.rows[1].item == "q"`,
	} {
		if assertionErrors := runner.EvaluateAssertions(execution.Output, []string{expression}); len(assertionErrors) != 0 {
			t.Fatalf("assertion %q failed: %v; output: %#v", expression, assertionErrors, execution.Output)
		}
	}
}

func TestProjectionUnavailableBindingSpreadRejected(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)
	source := `runtime.fail ( kind: "Unavailable", message: "expected failure" ) as failed
? on_error {
  xerr.KindUnavailable -> { ...failed, fallback: true }
}`
	_, err = runner.Execute(t.Context(), cfg, source, "unavailable_binding_spread.nflow", nil)
	if err == nil || !strings.Contains(err.Error(), `pipeline binding "failed" is unavailable because its action failed`) {
		t.Fatalf("Execute() error = %v, want unavailable-binding spread error", err)
	}
}

func TestProjectionSpreadOnlyAcceptsLexicalBindings(t *testing.T) {
	t.Parallel()
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)
	for _, source := range []string{
		"@pipeline probe\n  { defaults: { a: 1 } }\n  -> { ...defaults }\n@end\npipeline.probe",
		"@pipeline probe\n  { a: 1 }\n  -> { ...__root__ }\n@end\npipeline.probe",
	} {
		if _, err := runner.Execute(t.Context(), cfg, source, "non_binding_spread.nflow", nil); err == nil || !strings.Contains(err.Error(), "cannot spread unknown identifier") {
			t.Fatalf("Execute() error = %v, want unknown spread identifier error", err)
		}
	}
}
