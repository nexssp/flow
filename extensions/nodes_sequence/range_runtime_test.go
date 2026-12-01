package nodes_sequence_test

import (
	"io/fs"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/nodes_sequence"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRangeExecutableFixtures(t *testing.T) {
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)

	fixtures := nodes_sequence.Bundle(nil).Fixtures
	for _, name := range []string{"range.nflow", "range_pipeline_input.nflow", "range_zero.nflow"} {
		t.Run(name, func(t *testing.T) {
			fixture, err := fs.ReadFile(fixtures, "nflows/"+name)
			ktest.RequireNoError(t, err)

			execution, err := runner.Execute(t.Context(), cfg, string(fixture), name, nil)
			ktest.RequireNoError(t, err)
			assertions, ok := execution.Meta["asserts"].([]string)
			ktest.RequireCondition(t, ok && len(assertions) > 0, "fixture has no @assert metadata: %#v", execution.Meta["asserts"])
			positions, ok := execution.Meta["asserts.positions"].([]compiler.Position)
			ktest.RequireCondition(t, ok, "fixture has no assertion position metadata: %#v", execution.Meta["asserts.positions"])
			failures := runner.EvaluateAssertionsContextWithPositions(t.Context(), execution.Output, assertions, positions)
			ktest.RequireLen(t, failures, 0)
		})
	}
}

func TestRangeRejectsNonIntegerStaticArgumentsDuringCompilation(t *testing.T) {
	cfg, err := runner.BuildConfig(native.Bundles())
	ktest.RequireNoError(t, err)

	for _, tc := range []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "string start",
			source: `sequence.range ( start: "abc", count: 4 )`,
			want:   "sequence.range.start: expected integer",
		},
		{
			name:   "fractional count",
			source: `sequence.range ( start: 0, count: 4.5 )`,
			want:   "sequence.range.count: expected integer",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.Execute(t.Context(), cfg, tc.source, "invalid_range.nflow", nil)
			ktest.RequireErrorContains(t, err, tc.want)
		})
	}
}
