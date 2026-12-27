package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func buildPrecompiledFromPath(t *testing.T, flowPath string) string {
	t.Helper()
	binaryPath := ensureExeSuffix(filepath.Join(t.TempDir(), "generated"))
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
		t.Fatalf("precompiled build of %s returned %d", flowPath, code)
	}
	return binaryPath
}

func TestRunBuildPrecompiledApprovalSuspendsAndResumes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled approval build in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "approval", "nflows", "declaration.nflow")
	binaryPath := buildPrecompiledFromPath(t, flowPath)
	journalDir := t.TempDir()
	run := func(args ...string) (string, string, int) {
		t.Helper()
		command := exec.CommandContext(t.Context(), binaryPath, args...)
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		err := command.Run()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("run generated approval binary: %v", err)
			}
			code = exitErr.ExitCode()
		}
		return stdout.String(), stderr.String(), code
	}
	_, stderr, code := run("--json", "--journal-dir", journalDir, "--execution-id", "approval-check", `{}`)
	if code != 3 {
		t.Fatalf("unapproved run exit code = %d, want 3; stderr:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "Approval required: gate finance_review (role finance_reviewer): review transfer TR-1042") {
		t.Fatalf("unapproved stderr = %q, want approval gate suspension", stderr)
	}
	stdout, stderr, code := run("--json", "--approval=finance_review", "--journal-dir", journalDir, "--execution-id", "approval-check", `{}`)
	if code != 0 {
		t.Fatalf("approved resume exit code = %d, want 0; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	var output map[string]any
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("decode approved output: %v\nstdout:\n%s", err, stdout)
	}
	if output["status"] != "approved" || output["transfer_id"] != "TR-1042" {
		t.Fatalf("approved output = %#v, want approved TR-1042", output)
	}
}

func TestRunBuildPrecompiledPoolFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled pool build in short mode")
	}
	flowPath := filepath.Join("..", "extensions", "pool", "nflows", "pool_action.nflow")
	binaryPath := buildPrecompiledFromPath(t, flowPath)
	stdout, err := exec.CommandContext(t.Context(), binaryPath, "--json", `{}`).Output()
	if err != nil {
		t.Fatalf("run generated pool binary: %v\nstdout:\n%s", err, stdout)
	}
	var output map[string]any
	if err := json.Unmarshal(stdout, &output); err != nil {
		t.Fatalf("decode generated pool output: %v\nstdout:\n%s", err, stdout)
	}
	if !reflect.DeepEqual(output, map[string]any{"value": "p"}) {
		t.Fatalf("generated pool output = %#v, want value=p", output)
	}
}

func TestRunBuildPrecompiledNestedPipelineFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled nested pipeline build in short mode")
	}
	sourceDir := filepath.Join("..", "extensions", "include", "nflows")
	workDir := t.TempDir()
	for source, target := range map[string]string{
		"pipeline_include.nflow":         "pipeline_include.nflow",
		"pipeline_include--child.nflow":  "child.nflow",
		"pipeline_include--nested.nflow": "nested.nflow",
	} {
		data, err := os.ReadFile(filepath.Join(sourceDir, source))
		if err != nil {
			t.Fatalf("read %s: %v", source, err)
		}
		//nolint:gosec // target is a test-controlled fixture basename under t.TempDir().
		if err := os.WriteFile(filepath.Join(workDir, target), data, 0o600); err != nil {
			t.Fatalf("stage %s: %v", target, err)
		}
	}
	flowPath := filepath.Join(workDir, "pipeline_include.nflow")
	binaryPath := buildPrecompiledFromPath(t, flowPath)
	stdout, err := exec.CommandContext(t.Context(), binaryPath, "--json", `{}`).Output()
	if err != nil {
		t.Fatalf("run generated nested pipeline binary: %v\nstdout:\n%s", err, stdout)
	}
	var output any
	if err := json.Unmarshal(stdout, &output); err != nil {
		t.Fatalf("decode generated nested pipeline output: %v\nstdout:\n%s", err, stdout)
	}
	expected := map[string]any{
		"parent":    "parent-charge",
		"billing":   "child-charge",
		"payments":  "child-charge",
		"defaulted": "child-charge",
		"isolated":  "child-local-pipeline",
		"nested":    "nested-module",
	}
	if !reflect.DeepEqual(output, any(expected)) {
		t.Fatalf("generated nested pipeline output = %#v, want %#v", output, expected)
	}
}

func TestGenerateKernelProgramDeclarationOnlyUsesEmptyProgram(t *testing.T) {
	const source = "@pipeline secret\n  \"private\"\n@end"
	compiled := compileCodegenSource(t, source)
	program, err := generateKernelProgram(source, compiled, "declaration-only.nflow")
	if err != nil {
		t.Fatalf("generateKernelProgram: %v", err)
	}
	generated := generatedProgramSource(program, strings.Repeat("c", 64))
	if !strings.Contains(generated, "runner.NewGeneratedEmptyProgram()") {
		t.Fatalf("declaration-only generated program does not use the empty-program action:\n%s", generated)
	}
}
