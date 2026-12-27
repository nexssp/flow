package builder

import "testing"

func TestRunBuildPrecompiledDynamicArgumentsAndSpreadsMatchSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled argument parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_arguments.nflow", `{"name":"Julia","score":4,"tags":["nflow"],"defaults":{"name":"Julia","attempts":2},"enabled":true,"labels":{"team":"flow"}}`, nil)
}
