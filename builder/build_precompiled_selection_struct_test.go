package builder

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// TestRunBuildPrecompiledSelectionStructFixtureMatchesSourceExecution
// covers the generated Index-path emission: the producer is a schema-typed
// pipeline (`@pipeline charge(): ChargePlan`), so the generated plan
// literal carries Index paths and the generated binary must slim
// identically to source execution.
//
// Runtime-kind note (round-2 review): the generated pipeline helper
// returns the schema value as map[string]any, so in the generated binary
// Apply takes the map path; the struct index walk itself is covered
// end-to-end by the flowruntime unit tests. What this test pins for the
// generated path is (a) Index emission in the plan literal and (b)
// source/generated output parity including secret_extra absence.
func TestRunBuildPrecompiledSelectionStructFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled selection struct parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_selection_struct.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read selection struct fixture %q: %v", fixturePath, err)
	}
	// (a) The generated plan literal must carry precomputed Index paths.
	compiled, _ := compileCodegenFiles(t, string(fixture), nil)
	program, err := generateKernelProgram(string(fixture), compiled, "precompiled_selection_struct.nflow")
	if err != nil {
		t.Fatalf("generate selection struct program: %v", err)
	}
	if !strings.Contains(program.graphSource, "Index: []int{0}") || !strings.Contains(program.graphSource, "Index: []int{1}") {
		t.Fatalf("generated selection plan lacks Index paths:\n%s", program.graphSource)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, string(fixture), fixturePath, nil)
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}
	want := map[string]any{
		"payment_id":     "p1",
		"status":         "ok",
		"flowing_status": "ok",
		"has_secret":     false,
	}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source selection struct output = %#v, want %#v", expected, want)
	}
	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_selection_struct.nflow")
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{}`).Output()
	if err != nil {
		t.Fatalf("run generated selection struct binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated selection struct output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated selection struct outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
