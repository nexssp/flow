package builder

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestPrecompiledCompileAcceptsConfig(t *testing.T) {
	const source = "@config:strict=true\n@config {\n  limit: 4711\n}\n{ n: 1 } -> runtime.noop -> { total: @config.limit }\n"
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), cfg, source, "config.nflow")
	if err != nil {
		t.Fatalf("preflight config workflow: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), cfg, prepared)
	if err != nil {
		t.Fatalf("compile config workflow for precompiled build: %v", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		t.Fatal("config workflow was not marked eligible for precompiled compilation")
	}
	if compiled.Program == nil {
		t.Fatal("precompiled config compilation returned a nil program")
	}
}

func TestPrecompiledConfigBuildsRuntimeValuesAndStrictValidation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled config build integration test in short mode")
	}
	for _, test := range []struct {
		name       string
		source     string
		wantOutput string
		wantErrors []string
	}{
		{
			name: "config values are baked into the generated program",
			source: `@config:strict=true
@config {
  greeting: "hello"
}
@require runtime
{ message: @config.greeting } -> runtime.noop`,
			wantOutput: `{"message":"hello"}`,
		},
		{
			name: "strict validates typed action requests at runtime",
			source: `@config:strict=true
@require io
io.read_file(path: "")`,
			wantErrors: []string{"[Validation]", "ReadFileRequest.path", "'required' tag"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := filepath.Join(workDir, "config.nflow")
			if err := os.WriteFile(flowPath, []byte(test.source), 0o600); err != nil {
				t.Fatalf("write config fixture: %v", err)
			}
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "config-flow"))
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
			if code := RunBuildWithCompiler(t.Context(), []string{flowPath, "--precompiled", "-o", binaryPath}, SourceRequires, compile); code != 0 {
				t.Fatalf("precompiled config build returned %d", code)
			}
			cmd := exec.CommandContext(t.Context(), binaryPath, "--json")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			runErr := cmd.Run()
			if len(test.wantErrors) > 0 {
				if runErr == nil {
					t.Fatalf("strict precompiled executable accepted an invalid request; stdout:\n%s", stdout.String())
				}
				output := stdout.String() + stderr.String()
				for _, want := range test.wantErrors {
					if !strings.Contains(output, want) {
						t.Errorf("strict validation output %q does not contain %q", output, want)
					}
				}
				return
			}
			if runErr != nil {
				t.Fatalf("precompiled config executable failed: %v\nstdout:\n%s\nstderr:\n%s", runErr, stdout.String(), stderr.String())
			}
			if got := strings.TrimSpace(stdout.String()); got != test.wantOutput {
				t.Fatalf("precompiled config output = %q, want %q", got, test.wantOutput)
			}
		})
	}
}
