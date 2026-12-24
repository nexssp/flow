package projection_test

import (
	"io/fs"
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
	input := map[string]any{"marker": "original", "original_only": true, "a": 999}
	execution, err := runner.Execute(t.Context(), cfg, string(source), "binding_spread.nflow", input)
	ktest.RequireNoError(t, err)
	assertionErrors := runner.EvaluateAssertions(execution.Output, []string{
		`result.a == 999`,
		`result.b == 2`,
		`result.nested.x == 10`,
		`result.original_only == true`,
		`result.marker == "current"`,
		`result.c == 3`,
		`len(result.rows) == 2`,
		`result.rows[0].a == 1`,
		`result.rows[0].b == 2`,
		`result.rows[0].nested.x == 10`,
		`result.rows[0].item == "p"`,
		`result.rows[1].item == "q"`,
	})
	if len(assertionErrors) != 0 {
		t.Fatalf("assertion errors: %v; output: %#v", assertionErrors, execution.Output)
	}
}
