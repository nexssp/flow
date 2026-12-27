package builder

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledLoopsScopeRaceLetMatchSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled control-flow parity build in short mode")
	}
	assertPrecompiledFixtureParity(t, "precompiled_control.nflow", `{}`, nil)
}

func TestRunBuildPrecompiledGoActionIncludeSchemaAliasCollision(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled Go-action alias build in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "goactions", "nflows", "included_schema_alias_collision.nflow")
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated-goalias"))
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
	if code := RunBuildWithCompiler(ctx, []string{flowPath, "--precompiled", "--debug", "-o", binaryPath}, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled Go-action alias build returned %d", code)
	}
	stdout, err := exec.CommandContext(ctx, binaryPath, "--json", `{"remote":{"text":"hello"},"local":{"label":"world"}}`).Output()
	if err != nil {
		t.Fatalf("run generated Go-action alias binary: %v\nstdout:\n%s", err, stdout)
	}
	var output struct {
		Length int `json:"length"`
	}
	if err := json.Unmarshal(stdout, &output); err != nil {
		t.Fatalf("decode generated Go-action alias output: %v\nstdout:\n%s", err, stdout)
	}
	if output.Length != 10 {
		t.Fatalf("generated Go-action alias output = %#v, want length 10", output)
	}
}
