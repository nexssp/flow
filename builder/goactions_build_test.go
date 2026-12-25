package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestValidateGoActionImportsUsesGeneratedModuleGraph(t *testing.T) {
	goMod := "module nflow-harness\n\ngo 1.27.5\n\nrequire (\n\tgithub.com/nexssp/flow v0.0.0\n\texample.com/known v1.2.3\n)\n"
	allowed := goactionscodegen.Generated{Imports: []goactionscodegen.GoImport{
		{Action: "normalize", Path: "context"},
		{Action: "normalize", Path: "example.com/known/subpkg"},
		{Action: "normalize", Path: "github.com/nexssp/flow/compiler"},
	}}
	if err := validateGoActionImports(allowed, goMod); err != nil {
		t.Fatalf("validateGoActionImports rejected available imports: %v", err)
	}

	missing := goactionscodegen.Generated{Imports: []goactionscodegen.GoImport{{
		Action: "normalize", Path: "example.com/missing/pkg",
		Position: compiler.Position{File: "flow.nflow", Line: 17, Col: 2},
	}}}
	err := validateGoActionImports(missing, goMod)
	position, ok := compiler.PositionOf(err)
	if !ok || position.File != "flow.nflow" || position.Line != 17 || position.Col != 2 {
		t.Fatalf("import error position = %#v (found %t), want flow.nflow:17:2; error: %v", position, ok, err)
	}
	for _, expected := range []string{"example.com/missing/pkg", "not in the generated build module", "@require"} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("import error %q does not contain %q", err, expected)
		}
	}
}

func TestGoActionStandaloneBuildModes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action build integration test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "basic.nflow"))
	if err != nil {
		t.Fatalf("read runnable Go-action fixture: %v", err)
	}
	for _, mode := range []string{"normal", "precompiled"} {
		t.Run(mode, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := writeGoActionTestSource(t, workDir, source)
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode == "precompiled")
			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"name":"  Ada   Lovelace ","email":" ADA@Example.COM "}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("built executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode executable output %q: %v", stdout.String(), err)
			}
			if result["name"] != "Ada Lovelace" || result["email"] != "ada@example.com" || result["age"] != float64(21) {
				t.Fatalf("Go action output = %#v", result)
			}

			invalid := exec.CommandContext(t.Context(), binaryPath, "--json", `{"email":"ada@example.com"}`)
			var invalidStderr bytes.Buffer
			invalid.Stderr = &invalidStderr
			if err := invalid.Run(); err == nil {
				t.Fatal("built executable accepted an input missing the required name field")
			}
			if !strings.Contains(invalidStderr.String(), "name") {
				t.Fatalf("required-field error = %q, want a name validation diagnostic", invalidStderr.String())
			}
		})
	}
}

func TestGoActionDurationStringInput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping standalone Go-action duration test in short mode")
	}
	source, err := os.ReadFile(filepath.Join("..", "extensions", "goactions", "nflows", "duration.nflow"))
	if err != nil {
		t.Fatalf("read duration Go-action fixture: %v", err)
	}
	for _, mode := range []string{"normal", "precompiled"} {
		t.Run(mode, func(t *testing.T) {
			workDir := t.TempDir()
			flowPath := writeGoActionTestSource(t, workDir, source)
			binaryPath := ensureExeSuffix(filepath.Join(workDir, "go-action-duration"))
			buildGoActionTestBinary(t, flowPath, binaryPath, mode == "precompiled")

			cmd := exec.CommandContext(t.Context(), binaryPath, "--json", `{"timeout":"5s"}`)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("built duration executable failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			var result map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode duration output %q: %v", stdout.String(), err)
			}
			if result["timeout"] != float64(5_000_000_000) {
				t.Fatalf("Go-action duration output = %#v, want 5s in nanoseconds", result)
			}
		})
	}
}

func writeGoActionTestSource(t *testing.T, dir string, source []byte) string {
	t.Helper()
	flowFile, err := os.CreateTemp(dir, "go-action-*.nflow")
	if err != nil {
		t.Fatalf("create temporary Go-action fixture: %v", err)
	}
	if _, err := flowFile.Write(source); err != nil {
		_ = flowFile.Close()
		t.Fatalf("write temporary Go-action fixture: %v", err)
	}
	if err := flowFile.Close(); err != nil {
		t.Fatalf("close temporary Go-action fixture: %v", err)
	}
	return flowFile.Name()
}

func buildGoActionTestBinary(t *testing.T, flowPath, binaryPath string, precompiled bool) {
	t.Helper()
	args := []string{flowPath, "-o", binaryPath}
	if !precompiled {
		if code := runBuild(args); code != 0 {
			t.Fatalf("nflow build returned %d", code)
		}
		return
	}
	args = append(args, "--precompiled")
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
	if code := RunBuildWithCompiler(t.Context(), args, SourceRequires, compile); code != 0 {
		t.Fatalf("precompiled nflow build returned %d", code)
	}
}
