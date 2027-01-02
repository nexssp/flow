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

func TestRunBuildPrecompiledModifierAndHookFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled modifier and hook parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_modifiers.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read modifier fixture %q: %v", fixturePath, err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	payload := map[string]any{"name": "Ada"}
	sourceExecution, err := runner.Execute(ctx, config, string(fixture), fixturePath, payload)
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
		"verified": true,
		"payload":  map[string]any{"name": "Ada"},
		"probe": map[string]any{
			"verified": true,
			"payload":  map[string]any{"name": "Ada"},
		},
	}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source modifier/hook output = %#v, want %#v", expected, want)
	}

	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_modifiers.nflow")
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{"name":"Ada"}`).Output()
	if err != nil {
		t.Fatalf("run generated modifier/hook binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated modifier/hook output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated modifier/hook outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
