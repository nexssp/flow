package cli

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInit_ProjectScaffolding(t *testing.T) {
	tempDir := t.TempDir()
	t.Chdir(tempDir)

	if code := runInit([]string{}); code != 0 {
		t.Fatalf("runInit failed with code %d", code)
	}

	if _, err := os.Stat(filepath.Join(tempDir, "workflow.nflow")); err != nil {
		t.Fatalf("expected workflow.nflow to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "helpers", "library.go")); err != nil {
		t.Fatalf("expected helpers/library.go to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "README.md")); err != nil {
		t.Fatalf("expected README.md to exist: %v", err)
	}
	workflow, err := os.ReadFile(filepath.Join(tempDir, "workflow.nflow"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), `@assert: result.length == 16`) {
		t.Fatalf("generated workflow has a stale length assertion:\n%s", workflow)
	}
}

func TestInit_ProjectScaffoldingPreservesExistingTargets(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		wantCode int
	}{
		{name: "workflow", path: "workflow.nflow", wantCode: 0},
		{name: "helper", path: filepath.Join("helpers", "library.go"), wantCode: 2},
		{name: "readme", path: "README.md", wantCode: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targetDir := filepath.Join(t.TempDir(), "project")
			existingPath := filepath.Join(targetDir, tt.path)
			if err := os.MkdirAll(filepath.Dir(existingPath), 0o755); err != nil {
				t.Fatal(err)
			}
			original := []byte("keep this existing file: " + tt.path)
			if err := os.WriteFile(existingPath, original, 0o600); err != nil {
				t.Fatal(err)
			}

			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatalf("create stderr pipe: %v", err)
			}
			previousStderr := os.Stderr
			os.Stderr = writer
			defer func() { os.Stderr = previousStderr }()
			code := scaffoldProject(targetDir)
			_ = writer.Close()
			os.Stderr = previousStderr
			stderr, err := io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				t.Fatalf("read stderr: %v", err)
			}
			if code != tt.wantCode {
				t.Errorf("scaffoldProject exit code = %d, want %d", code, tt.wantCode)
			}
			if tt.path != "workflow.nflow" && (!strings.Contains(string(stderr), "refusing to overwrite") || !strings.Contains(string(stderr), existingPath)) {
				t.Errorf("conflict message = %q, want overwrite warning naming %q", stderr, existingPath)
			}
			got, err := os.ReadFile(existingPath)
			if err != nil {
				t.Fatalf("read pre-existing target: %v", err)
			}
			if !bytes.Equal(got, original) {
				t.Errorf("pre-existing target changed: got %q, want %q", got, original)
			}
			for _, generated := range []string{
				"workflow.nflow",
				filepath.Join("helpers", "library.go"),
				"README.md",
			} {
				if generated == tt.path {
					continue
				}
				if _, err := os.Lstat(filepath.Join(targetDir, generated)); err == nil {
					t.Errorf("scaffolding created %q despite existing target %q", generated, tt.path)
				} else if !os.IsNotExist(err) {
					t.Errorf("stat generated path %q: %v", generated, err)
				}
			}
		})
	}
}

func TestInit_BundleScaffolding(t *testing.T) {
	tempDir := t.TempDir()
	t.Chdir(tempDir)

	if code := runInit([]string{"--bundle"}); code != 0 {
		t.Fatalf("runInit --bundle failed with code %d", code)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "nexssflow", "library.go")); err != nil {
		t.Fatalf("expected nexssflow/library.go: %v", err)
	}

	if code := runInit([]string{"--bundle", "nexssflow_dev"}); code != 0 {
		t.Fatalf("runInit --bundle nexssflow_dev failed with code %d", code)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "nexssflow_dev", "library.go")); err != nil {
		t.Fatalf("expected nexssflow_dev/library.go: %v", err)
	}
}

func TestInit_BundleRejectsInvalidPackageIdentifier(t *testing.T) {
	tempDir := t.TempDir()
	t.Chdir(tempDir)

	if code := runInit([]string{"--bundle", "bad-package"}); code == 0 {
		t.Fatal("runInit accepted a directory name that is not a Go package identifier")
	}
	if _, err := os.Stat(filepath.Join(tempDir, "bad-package")); !os.IsNotExist(err) {
		t.Fatalf("invalid package directory was created: %v", err)
	}
}

func TestInit_BundleQuotesActionIDFromWorkingDirectory(t *testing.T) {
	parent := t.TempDir()
	directoryName := `project"; func injected() {}`
	if runtime.GOOS == "windows" {
		// Windows filenames cannot contain double quotes. Exercise the generated
		// Go quoting through the renderer, and use a valid path for the CLI run.
		directoryName = `project; func injected() {}`
	}
	workingDir := filepath.Join(parent, directoryName)
	if err := os.Mkdir(workingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(workingDir)

	if code := runInit([]string{"--bundle"}); code != 0 {
		t.Fatalf("runInit --bundle failed with code %d", code)
	}
	source, err := os.ReadFile(filepath.Join(workingDir, "nexssflow", "library.go"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "library.go", source, parser.AllErrors); err != nil {
		t.Fatalf("scaffold generated invalid Go: %v\n%s", err, source)
	}
	if runtime.GOOS == "windows" {
		source = []byte(bundleScaffoldSource("nexssflow", `project"; func injected() {}`))
		if _, err := parser.ParseFile(token.NewFileSet(), "library.go", source, parser.AllErrors); err != nil {
			t.Fatalf("scaffold renderer generated invalid Go for a quoted action ID: %v\n%s", err, source)
		}
	}
}
