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

func TestRunBuildPrecompiledStreamFixtureMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled stream parity build in short mode")
	}
	fixturePath, err := filepath.Abs(filepath.Join("testdata", "precompiled_stream.nflow"))
	if err != nil {
		t.Fatalf("resolve stream fixture: %v", err)
	}
	dataDir := t.TempDir()
	inputDir := filepath.Join(dataDir, "stream-input")
	if err := os.MkdirAll(inputDir, 0o755); err != nil {
		t.Fatalf("create stream input directory: %v", err)
	}
	for name, content := range map[string]string{
		"a.txt":      "alpha",
		"b.txt":      "beta",
		"ignored.md": "ignored",
	} {
		if err := os.WriteFile(filepath.Join(inputDir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write stream input %s: %v", name, err)
		}
	}
	ctx := t.Context()
	runBinary := func(binaryPath string) []byte {
		t.Helper()
		command := exec.CommandContext(ctx, binaryPath, "--json")
		command.Dir = dataDir
		stdout, runErr := command.Output()
		if runErr != nil {
			t.Fatalf("run %s: %v\nstdout:\n%s", filepath.Base(binaryPath), runErr, stdout)
		}
		return stdout
	}

	sourceBinary := ensureExeSuffix(filepath.Join(t.TempDir(), "source-stream"))
	if code := RunBuild(ctx, []string{fixturePath, "--embedded", "--debug", "-o", sourceBinary}, SourceRequires); code != 0 {
		t.Fatalf("source stream build returned %d", code)
	}
	sourceOutput := runBinary(sourceBinary)
	var expected any
	if err := json.Unmarshal(sourceOutput, &expected); err != nil {
		t.Fatalf("decode source stream output: %v\nstdout:\n%s", err, sourceOutput)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-stream"))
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
		t.Fatalf("precompiled stream build returned %d", code)
	}
	generatedOutput := runBinary(binaryPath)
	var actual any
	if err := json.Unmarshal(generatedOutput, &actual); err != nil {
		t.Fatalf("decode generated stream output: %v\nstdout:\n%s", err, generatedOutput)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated stream outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
	items, ok := actual.([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("generated stream output = %#v, want two collected items", actual)
	}
	written, err := os.ReadFile(filepath.Join(dataDir, "stream-output", "records.txt"))
	if err != nil {
		t.Fatalf("read out.file result: %v", err)
	}
	if string(written) != "alphabeta" {
		t.Fatalf("out.file content = %q, want %q", string(written), "alphabeta")
	}
}
