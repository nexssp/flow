package builder

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledSelectionFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled selection parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_selection.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read selection fixture %q: %v", fixturePath, err)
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
		"payment_id": "p1",
		"status":     "ok",
		"flowing_id": "p1",
		"has_secret": false,
	}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source selection output = %#v, want %#v", expected, want)
	}
	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_selection.nflow")
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{}`).Output()
	if err != nil {
		t.Fatalf("run generated selection binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated selection output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated selection outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
