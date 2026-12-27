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

func TestRunBuildPrecompiledIfExpressionFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled if-expression parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_if_expressions.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read if-expression fixture %q: %v", fixturePath, err)
	}
	source := string(fixture)
	ctx := t.Context()
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-if-expressions"))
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
		t.Fatalf("precompiled if-expression build returned %d", code)
	}

	for _, test := range []struct {
		payload map[string]any
		want    map[string]any
	}{
		{payload: map[string]any{"value": 4}, want: map[string]any{"positive": true, "doubled": float64(8)}},
		{payload: map[string]any{"value": -2}, want: map[string]any{"positive": false, "doubled": float64(-4)}},
	} {
		config, err := runner.BuildConfig(native.Bundles())
		if err != nil {
			t.Fatalf("runner.BuildConfig: %v", err)
		}
		sourceExecution, err := runner.Execute(ctx, config, source, fixturePath, test.payload)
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
		if !reflect.DeepEqual(expected, test.want) {
			t.Fatalf("source output = %#v, want %#v", expected, test.want)
		}
		payloadJSON, err := json.Marshal(test.payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		stdout, err := exec.CommandContext(ctx, binaryPath, "--json", string(payloadJSON)).Output()
		if err != nil {
			t.Fatalf("run generated if-expression binary: %v\nstdout:\n%s", err, stdout)
		}
		var actual any
		if err := json.Unmarshal(stdout, &actual); err != nil {
			t.Fatalf("decode generated if-expression output: %v\nstdout:\n%s", err, stdout)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("source and generated if-expression outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
		}
	}
}
