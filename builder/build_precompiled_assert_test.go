package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func buildPrecompiledFixtureBinary(t *testing.T, fixtureName string) string {
	t.Helper()
	fixturePath := filepath.Join("testdata", fixtureName)
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), strings.TrimSuffix(fixtureName, ".nflow")))
	ctx := t.Context()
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
		t.Fatalf("precompiled assertion build for %s returned %d", fixtureName, code)
	}
	return binaryPath
}

func TestRunBuildPrecompiledAssertFixturePasses(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled assertion build in short mode")
	}
	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_assert.nflow")
	payload := `{"ok":true,"amount":3,"items":["a","b"]}`
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("precompiled assertion binary failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var output map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("decode generated assertion output %q: %v", stdout.String(), err)
	}
	want := map[string]any{"ok": true, "amount": float64(3), "items": []any{"a", "b"}}
	if !reflect.DeepEqual(output, want) {
		t.Fatalf("generated assertion output = %#v, want %#v", output, want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("passing generated assertions wrote stderr: %s", stderr.String())
	}

	verbose := exec.CommandContext(t.Context(), binaryPath, "--json", "--verbose", payload)
	var verboseOut, verboseErr bytes.Buffer
	verbose.Stdout = &verboseOut
	verbose.Stderr = &verboseErr
	if err := verbose.Run(); err != nil {
		t.Fatalf("verbose precompiled assertion binary failed: %v\nstdout:\n%s\nstderr:\n%s", err, verboseOut.String(), verboseErr.String())
	}
	for _, wantText := range []string{"🧪 ASSERTIONS (6)", "✓ all assertions passed"} {
		if !strings.Contains(verboseErr.String(), wantText) {
			t.Fatalf("verbose assertion output %q does not contain %q", verboseErr.String(), wantText)
		}
	}
}

func TestRunBuildPrecompiledAssertFixtureFailsWithExitCodeOne(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled assertion build in short mode")
	}
	binaryPath := buildPrecompiledFixtureBinary(t, "precompiled_assert_failure.nflow")
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"ok":false}`)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatalf("precompiled assertion binary unexpectedly passed\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("precompiled assertion binary error = %v, want exit code 1", err)
	}
	if !strings.Contains(stderr.String(), "✗") || !strings.Contains(stderr.String(), "ok == true") || !strings.Contains(stderr.String(), "(got false)") || !strings.Contains(stderr.String(), "exit status: 1") {
		t.Fatalf("precompiled assertion stderr = %q, want failed assertion report", stderr.String())
	}
}
