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

func TestRunBuildPrecompiledPipelineFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled pipeline parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_pipeline.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read pipeline fixture %q: %v", fixturePath, err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, string(fixture), fixturePath, map[string]any{"value": 3})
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
	want := map[string]any{"value": float64(7), "label": "computed"}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source pipeline output = %#v, want %#v", expected, want)
	}

	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_pipeline.nflow")
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{"value":3}`).Output()
	if err != nil {
		t.Fatalf("run generated pipeline binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated pipeline output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated pipeline outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
	invalidOutput, invalidErr := exec.CommandContext(ctx, binaryPath, "--json", `{"value":"not-an-int"}`).CombinedOutput()
	if invalidErr == nil {
		t.Fatalf("generated pipeline accepted an invalid request: %s", invalidOutput)
	}
	if !strings.Contains(string(invalidOutput), "schema ValueInput") {
		t.Fatalf("generated pipeline invalid request error = %q, want ValueInput validation failure", invalidOutput)
	}
}
