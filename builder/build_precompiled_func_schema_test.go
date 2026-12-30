package builder

import "testing"

func TestRunBuildPrecompiledSchemaTypedFuncMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled schema @func parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_func_schema.nflow", `{}`, nil)
}
