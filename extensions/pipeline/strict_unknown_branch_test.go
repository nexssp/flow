package pipeline_test

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestStrictTypesPropagateUnknownBranchToTypedBoundary(t *testing.T) {
	unknown := action.New("strict.branch_unknown", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "strict-unknown-branch-test",
		Libraries: []action.Library{{Name: "strict", Actions: []action.AnyAction{unknown}}},
	}))
	ktest.RequireNoError(t, err)
	for _, test := range []struct {
		name       string
		expression string
	}{
		{name: "conditional", expression: `true ? { ok: true } : strict.branch_unknown`},
		{name: "match", expression: `match { true -> { ok: true }, _ -> strict.branch_unknown }`},
		{name: "if", expression: `if (true) { { ok: true } } else { strict.branch_unknown }`},
		{name: "race", expression: `race { { ok: true }, strict.branch_unknown }`},
		{name: "on_error", expression: `strict.branch_unknown ? on_error { else -> { ok: true } }`},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := `@schema Response {
  ok! bool
}
@pipeline bad(): !Response
  ` + test.expression + `
@end
pipeline.bad
`
			_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-branch.nflow")
			requireStrictCompileError(t, err, "contract mismatch pipeline body -> response schema Response", "strict type mode requires a statically known value type")
		})
	}
}

func TestStrictTypesReportActualIncompatibleBranchNumbers(t *testing.T) {
	unknown := action.New("strict.branch_unknown", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "strict-unknown-branch-index-test",
		Libraries: []action.Library{{Name: "strict", Actions: []action.AnyAction{unknown}}},
	}))
	ktest.RequireNoError(t, err)
	source := `match {
  true -> strict.branch_unknown,
  false -> true,
  _ -> "text"
}`
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-branch-index.nflow")
	requireStrictCompileError(t, err, "match branches have incompatible types (branch 2 is bool, branch 3 is string)")
}
