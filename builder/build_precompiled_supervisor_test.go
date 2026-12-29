package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	nodessupervisor "github.com/nexssp/flow/extensions/nodes_supervisor"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledSupervisorServeMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled supervisor parity build in short mode")
	}
	fixturePath := filepath.Join("testdata", "precompiled_supervisor_serve.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read supervisor fixture %q: %v", fixturePath, err)
	}
	config, err := runner.BuildConfig(append(native.Bundles(), nodessupervisor.Bundle(nil)))
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	ctx := t.Context()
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

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "precompiled_supervisor_serve"))
	compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
		prepared, err := runner.Preflight(ctx, config, source, name)
		if err != nil {
			return runner.Compilation{}, err
		}
		return runner.CompilePreparedForPrecompiledBuild(ctx, config, prepared)
	}
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled supervisor build returned %d", code)
	}
	cmd := exec.CommandContext(ctx, binaryPath, "--json", `{}`)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run generated supervisor binary: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var actual any
	if err := json.Unmarshal(stdout.Bytes(), &actual); err != nil {
		actual = strings.TrimSpace(stdout.String())
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("source and generated supervisor outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
	}
}
