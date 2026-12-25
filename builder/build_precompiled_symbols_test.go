package builder

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledSymbolsMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled symbols parity build in short mode")
	}
	const source = `@symbols policy {
  pending
  role: "reviewer"
  label: string = "typed-string"
  attempts: int = 3
  ratio: float64 = 1.25
	enabled: bool = true
	timeout: duration = 1500ms
}

runtime.noop(value: {
  pending: policy.pending,
  role: policy.role,
  label: policy.label,
  attempts: policy.attempts,
  ratio: policy.ratio,
  enabled: policy.enabled,
  timeout: policy.timeout,
  nested: [policy.attempts, {duration: policy.timeout}],
}) -> runtime.noop(attempts: policy.attempts, timeout: policy.timeout)`

	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, "symbols-parity.nflow", map[string]any{})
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

	workDir := t.TempDir()
	flowPath := filepath.Join(workDir, "symbols.nflow")
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-symbols"))
	compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
		cfg, err := runner.BuildConfig(native.Bundles())
		if err != nil {
			return runner.Compilation{}, err
		}
		prepared, err := runner.Preflight(ctx, cfg, source, name)
		if err != nil {
			return runner.Compilation{}, err
		}
		return runner.CompilePreparedForPrecompiledBuild(ctx, cfg, prepared)
	}
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled symbols build returned %d", code)
	}

	command := exec.CommandContext(ctx, binaryPath, "--json")
	stdout, err := command.Output()
	if err != nil {
		t.Fatalf("run generated symbols binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated symbols output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}

func TestRunBuildPrecompiledLocalIncludeSymbolsMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled include-symbol parity build in short mode")
	}
	const rootSource = `@symbols policy { role: "root" }
@include "child.nflow" AS included
runtime.noop(value: {
  rootRole: policy.role,
  childRole: included.policy.role,
  attempts: included.policy.attempts,
  timeout: included.policy.timeout,
}) -> runtime.noop`
	const childSource = `@symbols policy {
  role: "child"
  attempts: int = 4
  timeout: duration = 2s
}`
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	workDir := t.TempDir()
	flowPath := filepath.Join(workDir, "include-symbols.nflow")
	if err := os.WriteFile(flowPath, []byte(rootSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "child.nflow"), []byte(childSource), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceExecution, err := runner.Execute(ctx, config, rootSource, flowPath, map[string]any{})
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

	binaryPath := ensureExeSuffix(filepath.Join(workDir, "generated-include-symbols"))
	compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
		cfg, err := runner.BuildConfig(native.Bundles())
		if err != nil {
			return runner.Compilation{}, err
		}
		prepared, err := runner.Preflight(ctx, cfg, source, name)
		if err != nil {
			return runner.Compilation{}, err
		}
		return runner.CompilePreparedForPrecompiledBuild(ctx, cfg, prepared)
	}
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled include-symbols build returned %d", code)
	}
	command := exec.CommandContext(ctx, binaryPath, "--json")
	stdout, err := command.Output()
	if err != nil {
		t.Fatalf("run generated include-symbols binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated include-symbols output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated included-symbol outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
