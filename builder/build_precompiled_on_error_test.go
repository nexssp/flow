package builder

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledConditionalOnErrorFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled conditional-on_error parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "on_error", "nflows", "precompiled_conditions.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read conditional-on_error fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, map[string]any{})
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

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-conditional-on-error"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled conditional-on_error build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated conditional-on_error binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated conditional-on_error output: %v\nstdout:\n%s", err, stdout)
	}
	expectedMap, ok := expected.(map[string]any)
	if !ok || expectedMap["kind"] != "Validation" || !strings.Contains(stringField(t, expectedMap, "message"), "invoice failed") {
		t.Fatalf("source conditional-on_error output = %#v, want Validation with invoice failure message", expected)
	}
	actualMap, ok := actual.(map[string]any)
	if !ok || actualMap["kind"] != "Validation" || !strings.Contains(stringField(t, actualMap, "message"), "invoice failed") {
		t.Fatalf("generated conditional-on_error output = %#v, want Validation with invoice failure message", actual)
	}
}

func TestRunBuildPrecompiledOnErrorGuardFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled on_error-guard parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "on_error", "nflows", "precompiled_guard.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read on_error-guard fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, map[string]any{})
	if err != nil {
		t.Fatalf("source execution: %v", err)
	}
	expectedJSON, err := json.Marshal(sourceExecution.Output)
	if err != nil {
		t.Fatalf("marshal source output: %v", err)
	}
	var expected map[string]any
	if err := json.Unmarshal(expectedJSON, &expected); err != nil {
		t.Fatalf("normalize source output: %v", err)
	}
	if expected["recovered"] != true || expected["kind"] != "Validation" || !strings.Contains(stringField(t, expected, "message"), "bad invoice") {
		t.Fatalf("source on_error-guard output = %#v, want Validation recovery", expected)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-on-error-guard"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled on_error-guard build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated on_error-guard binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual map[string]any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated on_error-guard output: %v\nstdout:\n%s", err, stdout)
	}
	if actual["recovered"] != true || actual["kind"] != "Validation" || !strings.Contains(stringField(t, actual, "message"), "bad invoice") {
		t.Fatalf("generated on_error-guard output = %#v, want Validation recovery", actual)
	}
}

func stringField(t *testing.T, values map[string]any, key string) string {
	t.Helper()
	value, ok := values[key].(string)
	if !ok {
		t.Fatalf("field %q = %#v, want string", key, values[key])
	}
	return value
}

func TestRunBuildPrecompiledOnErrorGuardRejectsFailedBinding(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled on_error-guard binding build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "on_error", "nflows", "precompiled_guard_unavailable.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read on_error-guard unavailable fixture %q: %v", fixturePath, err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	if _, err := runner.Execute(ctx, config, string(fixture), fixturePath, map[string]any{}); err == nil || !strings.Contains(err.Error(), `pipeline binding "failed" is unavailable because its action failed`) {
		t.Fatalf("source execution error = %v, want unavailable-binding error", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-on-error-guard-unavailable"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled on_error-guard unavailable build returned %d", code)
	}
	output, err := exec.CommandContext(ctx, binaryPath, "--json").CombinedOutput()
	if err == nil {
		t.Fatalf("generated on_error-guard executable accepted a failed binding; output:\n%s", output)
	}
	if !strings.Contains(string(output), `pipeline binding "failed" is unavailable because its action failed`) {
		t.Fatalf("generated on_error-guard output %q does not contain unavailable-binding error", output)
	}
}
