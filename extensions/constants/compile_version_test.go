package constants_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	constantsext "github.com/nexssp/flow/extensions/constants"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestCompileVersionFixture(t *testing.T) {
	t.Parallel()

	fixtures := constantsext.Bundle(nil).Fixtures
	source, err := fs.ReadFile(fixtures, "nflows/compile_version.nflow")
	if err != nil {
		t.Fatalf("read compile-version fixture: %v", err)
	}
	cfg, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("build runner config: %v", err)
	}
	result, err := runner.Execute(t.Context(), cfg, string(source), "nflows/compile_version.nflow", nil)
	if err != nil {
		t.Fatalf("execute compile-version fixture: %v", err)
	}
	if got, ok := result.Output.(string); !ok || got != compiler.Version {
		t.Fatalf("fixture output = %#v, want compiler version %q", result.Output, compiler.Version)
	}
}

func TestCompileVersionOverrideFixturesFailCompilation(t *testing.T) {
	t.Parallel()

	fixtures := constantsext.Bundle(nil).Fixtures
	for _, testCase := range []struct {
		fixture        string
		settings       string
		wantDiagnostic string
	}{
		{
			fixture:        "nflows/override_compile_version.nflow",
			wantDiagnostic: `@const: "nflow.compile.version" is reserved`,
		},
		{
			fixture:        "nflows/override_compile_version_load.nflow",
			settings:       "nflows/override_compile_version_load--settings.json",
			wantDiagnostic: `@const.load: "nflow.compile.version" is reserved`,
		},
	} {
		t.Run(testCase.fixture, func(t *testing.T) {
			t.Parallel()

			source, err := fs.ReadFile(fixtures, testCase.fixture)
			if err != nil {
				t.Fatalf("read fixture %q: %v", testCase.fixture, err)
			}
			directory := t.TempDir()
			if testCase.settings != "" {
				settings, readErr := fs.ReadFile(fixtures, testCase.settings)
				if readErr != nil {
					t.Fatalf("read settings fixture %q: %v", testCase.settings, readErr)
				}
				if writeErr := os.WriteFile(filepath.Join(directory, "settings.json"), settings, 0o600); writeErr != nil {
					t.Fatalf("write settings fixture: %v", writeErr)
				}
			}

			file := filepath.Join(directory, filepath.Base(testCase.fixture))
			_, _, err = compiler.Preprocess(
				t.Context(),
				compiler.NewDirectiveTable(constantsext.ConstDirective, constantsext.ConstLoadDirective),
				string(source),
				file,
			)
			if err == nil || !strings.Contains(err.Error(), testCase.wantDiagnostic) {
				t.Fatalf("Preprocess() error = %v, want diagnostic containing %q", err, testCase.wantDiagnostic)
			}
		})
	}
}
