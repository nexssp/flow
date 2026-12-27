package builder

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledLiteralOnlyFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled literal-only build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_literal.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read literal fixture %q: %v", fixturePath, err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, string(fixture), fixturePath, map[string]any{})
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
	want := map[string]any{"answer": float64(42), "nested": map[string]any{"ok": true}}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source literal output = %#v, want %#v", expected, want)
	}

	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_literal.nflow")
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated literal-only binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated literal output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated literal outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledInlineAssertFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled inline-assert build in short mode")
	}
	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_inline_assert.nflow")
	ctx := t.Context()

	var stdout, stderr bytes.Buffer
	passing := exec.CommandContext(ctx, binaryPath, "--json", `{"amount":4}`)
	passing.Stdout = &stdout
	passing.Stderr = &stderr
	if err := passing.Run(); err != nil {
		t.Fatalf("generated inline assert failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var output map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("decode generated inline-assert output %q: %v", stdout.String(), err)
	}
	if !reflect.DeepEqual(output, map[string]any{"amount": float64(4)}) {
		t.Fatalf("generated inline-assert output = %#v, want amount 4", output)
	}
	if stderr.Len() != 0 {
		t.Fatalf("passing inline assert wrote stderr: %s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	failing := exec.CommandContext(ctx, binaryPath, "--json", `{"amount":-1}`)
	failing.Stdout = &stdout
	failing.Stderr = &stderr
	err := failing.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("generated inline assert error = %v, want exit code 1\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "amount must be positive") {
		t.Fatalf("generated inline assert stderr = %q, want custom message", stderr.String())
	}
}
