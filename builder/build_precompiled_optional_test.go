package builder

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/nexssp/flow/extensions/template"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledOptionalTemplateBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping optional precompiled bundle integration test in short mode")
	}
	fixturePath := "testdata/precompiled_template.nflow"
	binaryPath := ensureExeSuffix(t.TempDir() + "/precompiled_template")
	compile := func(ctx context.Context, source, name string) (runner.Compilation, error) {
		bundles := append(native.Bundles(), template.Bundle(nil))
		cfg, err := runner.BuildConfig(bundles)
		if err != nil {
			return runner.Compilation{}, err
		}
		prepared, err := runner.Preflight(ctx, cfg, source, name)
		if err != nil {
			return runner.Compilation{}, err
		}
		return runner.CompilePreparedForPrecompiledBuild(ctx, cfg, prepared)
	}
	if code := RunBuildWithCompiler(t.Context(), []string{fixturePath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled assertion build for %s returned %d", fixturePath, code)
	}
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json", "{}")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("precompiled optional bundle binary failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if output := strings.TrimSpace(stdout.String()); output != "Hello Flow" {
		t.Fatalf("generated template output = %q, want %q", output, "Hello Flow")
	}
}
