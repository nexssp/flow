package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestRequireGenerateFiltersNativeAndRejectsQualifiedCollision(t *testing.T) {
	for _, source := range []string{
		"@require retry\nruntime.noop\n",
		"@require github.com/nexssp/flow/extensions/retry\nruntime.noop\n",
	} {
		nativeGlue := generateRequireGlueForTest(t, source)
		if strings.Contains(nativeGlue, "nexssreq") || strings.Contains(nativeGlue, "import (") {
			t.Fatalf("native requirement should not produce a Go package import:\n%s", nativeGlue)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "requires_gen.go", []byte(nativeGlue), parser.AllErrors); err != nil {
			t.Fatalf("native-only glue is invalid Go: %v\n%s", err, nativeGlue)
		}
	}

	id := "collision_" + strings.ToLower(filepath.Base(filepath.Dir(t.TempDir())))
	compiler.Register(id, func(_ map[string]string) compiler.Bundle {
		return compiler.Bundle{ID: id}
	})
	root := t.TempDir()
	flowPath := filepath.Join(root, "flow.nflow")
	outputPath := filepath.Join(root, "requires_gen.go")
	if err := os.WriteFile(flowPath, []byte("@require github.com/acme/"+id+"\nruntime.noop\n"), 0o600); err != nil {
		t.Fatalf("write flow source: %v", err)
	}
	var code int
	_, stderr := captureIO(t, func() {
		code = RunContext(t.Context(), []string{"require", "-o", outputPath, flowPath})
	})
	if code == 0 || !strings.Contains(stderr, `normalized bundle ID "`+id+`" is already registered`) {
		t.Fatalf("qualified collision returned code %d and stderr %q; want an explicit generation-time error", code, stderr)
	}
}

func generateRequireGlueForTest(t *testing.T, source string) string {
	t.Helper()

	root := t.TempDir()
	flowPath := filepath.Join(root, "flow.nflow")
	outputPath := filepath.Join(root, "requires_gen.go")
	if err := os.WriteFile(flowPath, []byte(source), 0o600); err != nil {
		t.Fatalf("write flow source: %v", err)
	}

	var code int
	_, stderr := captureIO(t, func() {
		code = RunContext(t.Context(), []string{"require", "-o", outputPath, flowPath})
	})
	if code != 0 {
		t.Fatalf("require command failed with code %d: %s", code, stderr)
	}
	generated, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read generated glue: %v", err)
	}
	return string(generated)
}
