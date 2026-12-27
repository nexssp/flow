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

func TestRunBuildPrecompiledFallbackOperatorFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled fallback-operator parity build in short mode")
	}
	fixturePath := filepath.Join("..", "extensions", "syntax", "nflows", "precompiled_fallback.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fallback fixture %q: %v", fixturePath, err)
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
	want := map[string]any{"fallback": "default_fallback"}
	if !reflect.DeepEqual(expected, want) {
		t.Fatalf("source fallback output = %#v, want %#v", expected, want)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-fallback"))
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
		t.Fatalf("precompiled fallback build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json").Output()
	if err != nil {
		t.Fatalf("run generated fallback binary: %v\nstdout:\n%s", err, stdout)
	}
	var actual any
	if err := json.Unmarshal(stdout, &actual); err != nil {
		t.Fatalf("decode generated fallback output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated fallback outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
