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
	source := `@schema Response {
  ok! bool
}
@pipeline bad(): !Response
  true ? { ok: true } : strict.branch_unknown
@end
pipeline.bad
`
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-branch.nflow")
	requireStrictCompileError(t, err, "contract mismatch pipeline body -> response schema Response", "strict type mode requires a statically known value type")
}
