package release_gate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestMasterInvalidFixturesFailWithExpectedDiagnostic(t *testing.T) {
	t.Parallel()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	paths, err := filepath.Glob(filepath.Join("invalid", "*.nflow"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("find invalid fixtures: %v (count=%d)", err, len(paths))
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			source, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			marker := "# @expect-compile-error "
			line, _, _ := strings.Cut(string(source), "\n")
			want, found := strings.CutPrefix(line, marker)
			if !found || strings.TrimSpace(want) == "" {
				t.Fatalf("%s: first line must contain %q", path, marker)
			}
			if _, compileErr := runner.Compile(t.Context(), config, string(source), path); compileErr == nil {
				t.Fatalf("%s: expected compile error containing %q", path, want)
			} else if !strings.Contains(compileErr.Error(), strings.TrimSpace(want)) {
				t.Fatalf("%s: compile error = %v, want substring %q", path, compileErr, strings.TrimSpace(want))
			}
		})
	}
}
