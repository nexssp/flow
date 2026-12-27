package builder

import "testing"

func TestRunBuildPrecompiledSchemaFieldsMatchSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled schema parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_schema_fields.nflow", `{}`, nil)
}

func TestRunBuildPrecompiledStrictSchemaValidateMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled schema strict parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_schema_strict.nflow", `{}`, map[string]any{"status": "validation"})
}
