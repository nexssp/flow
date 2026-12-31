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

func assertPrecompiledFixtureParity(t *testing.T, fixtureName, payload string, want map[string]any) {
	t.Helper()
	fixturePath := filepath.Join("testdata", fixtureName)
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %q: %v", fixturePath, err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(payload), &input); err != nil {
		t.Fatalf("decode payload %q: %v", payload, err)
	}
	sourceExecution, err := runner.Execute(ctx, config, string(fixture), fixturePath, input)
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
	if want != nil && !reflect.DeepEqual(expected, any(want)) {
		t.Fatalf("source output = %#v, want %#v", expected, want)
	}
	binaryPath := buildPrecompiledFixtureBinary(t, fixtureName)
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", payload).Output()
	if err != nil {
		t.Fatalf("run generated binary for %s: %v\nstdout:\n%s", fixtureName, err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated output for %s: %v\nstdout:\n%s", fixtureName, err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated outputs differ for %s\nsource:    %#v\ngenerated: %#v", fixtureName, expected, actual)
	}
}
