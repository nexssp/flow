package builder

import "testing"

func TestRunBuildPrecompiledSequenceRangeMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled sequence bundle parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_sequence.nflow", `{}`, nil)
}
