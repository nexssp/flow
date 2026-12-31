package builder

import "testing"

func TestRunBuildPrecompiledFixturesMatchSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled fixture parity builds in short mode")
	}
	tests := []struct {
		name    string
		fixture string
		payload string
		want    map[string]any
	}{
		{
			name:    "arguments",
			fixture: "precompiled_arguments.nflow",
			payload: `{"name":"Julia","score":4,"tags":["nflow"],"defaults":{"name":"Julia","attempts":2},"enabled":true,"labels":{"team":"flow"}}`,
		},
		{name: "control", fixture: "precompiled_control.nflow", payload: `{}`},
		{name: "func_schema", fixture: "precompiled_func_schema.nflow", payload: `{}`},
		{
			name:    "match",
			fixture: "precompiled_match.nflow",
			payload: `{"score":95,"tags":["alpha","beta"]}`,
			want: map[string]any{
				"tier": "HIGH", "tags": []any{"alpha", "beta"},
				"allTags": true, "anyLong": true, "noneEmpty": true, "oneBeta": true,
			},
		},
		{
			name:    "profile_const",
			fixture: "precompiled_profile_const.nflow",
			payload: `{}`,
			want:    map[string]any{"value": "Ada/2", "configured": "Ada"},
		},
		{name: "schema_fields", fixture: "precompiled_schema_fields.nflow", payload: `{}`},
		{
			name:    "schema_strict",
			fixture: "precompiled_schema_strict.nflow",
			payload: `{}`,
			want:    map[string]any{"status": "validation"},
		},
		{name: "sequence", fixture: "precompiled_sequence.nflow", payload: `{}`},
		{
			name:    "typed_input_scalar",
			fixture: "precompiled_pipeline_scalar_schema_input.nflow",
			payload: `{"value":"memory note"}`,
			want:    map[string]any{"value": "memory note"},
		},
		{
			name:    "typed_input_pointer_float32",
			fixture: "precompiled_pipeline_pointer_float32_input.nflow",
			payload: `{"score":0.75}`,
			want:    map[string]any{"score": float64(0.75)},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertPrecompiledFixtureParity(t, test.fixture, test.payload, test.want)
		})
	}
}
