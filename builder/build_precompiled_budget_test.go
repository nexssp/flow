package builder

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestHugeRangeIsRejectedInBothBuildModes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled budget build in short mode")
	}
	source := "@require runtime\n{ n: 1000000000 } -> runtime.noop -> { total: len(1..(.n)) }\n"
	fixturePath := filepath.Join(t.TempDir(), "huge_range.nflow")
	if err := os.WriteFile(fixturePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatal(err)
	}
	_, err = runner.Execute(ctx, config, source, fixturePath, map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "memory budget") {
		t.Fatalf("source execution error = %v, want memory budget error", err)
	}

	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "huge-range"))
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
	if code := RunBuildWithCompiler(ctx, []string{fixturePath, "--precompiled", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled build returned %d", code)
	}
	output, err := exec.CommandContext(ctx, binaryPath, "--json").CombinedOutput()
	if err == nil || !strings.Contains(string(output), "memory budget") {
		t.Fatalf("generated binary error = %v, output:\n%s", err, output)
	}
}
