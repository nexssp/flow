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

	"github.com/nexssp/flow/extensions/selftestkit"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledEventsRouteMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled events parity build in short mode")
	}
	config, err := runner.BuildConfig(append(native.Bundles(), selftestkit.Bundle(nil)))
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	for _, fixture := range []string{
		filepath.Join("..", "extensions", "events", "nflows", "route.nflow"),
		filepath.Join("testdata", "precompiled_events_direct_sink.nflow"),
	} {
		t.Run(filepath.Base(fixture), func(t *testing.T) {
			flowPath := fixture
			source, err := os.ReadFile(flowPath)
			if err != nil {
				t.Fatalf("read events fixture %q: %v", flowPath, err)
			}
			ctx := t.Context()
			sourceExecution, err := runner.Execute(ctx, config, string(source), flowPath, map[string]any{})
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

			binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "precompiled_events"))
			compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
				prepared, err := runner.Preflight(ctx, config, source, name)
				if err != nil {
					return runner.Compilation{}, err
				}
				return runner.CompilePreparedForPrecompiledBuild(ctx, config, prepared)
			}
			if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
				t.Fatalf("precompiled events build returned %d", code)
			}
			cmd := exec.CommandContext(ctx, binaryPath, "--json", `{}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run generated events binary: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var actual any
			if err := json.Unmarshal(stdout.Bytes(), &actual); err != nil {
				actual = strings.TrimSpace(stdout.String())
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("source and generated events outputs differ\nsource:    %#v\ngenerated: %#v", expected, actual)
			}
		})
	}
}
