package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestExtractTypeModeFlags(t *testing.T) {
	strict, remaining, err := extractTypeModeFlags([]string{"--json", "--types=strict", "--verbose"})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, strict, true)
	ktest.RequireEqual(t, strings.Join(remaining, " "), "--json --verbose")

	strict, remaining, err = extractTypeModeFlags([]string{"--types", "strict", "--json"})
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, strict, true)
	ktest.RequireEqual(t, strings.Join(remaining, " "), "--json")

	_, _, err = extractTypeModeFlags([]string{"--types=typo"})
	ktest.RequireErrorContains(t, err, "unknown --types value")
	_, _, err = extractTypeModeFlags([]string{"--types="})
	ktest.RequireErrorContains(t, err, "unknown --types value")
}

func TestStrictTypeFlagRejectsUntypedPipelineInRun(t *testing.T) {
	source := "@pipeline untyped\n  \"ok\"\n@end\npipeline.untyped"
	var code int
	stdout, _ := captureIO(t, func() {
		code = runSourceInProcess(context.Background(), source, "strict-run.nflow", []string{"--json"})
	})
	ktest.RequireEqual(t, code, 0)
	ktest.RequireStringContains(t, stdout, "ok")

	_, stderr := captureIO(t, func() {
		code = runSourceInProcess(context.Background(), source, "strict-run.nflow", []string{"--types=strict", "--json"})
	})
	ktest.RequireCondition(t, code != 0, "strict run unexpectedly succeeded")
	ktest.RequireStringContains(t, stderr, "strict type mode")
	ktest.RequireStringContains(t, stderr, "untyped request boundary and an untyped response boundary")
}

func TestStrictTypeFlagRejectsUntypedPipelineInLint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "strict-lint.nflow")
	source := "@pipeline untyped\n  \"ok\"\n@end\npipeline.untyped\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, exitCode := captureLintOutput(t, func() int {
		return runLint([]string{"--types=strict", path})
	})
	ktest.RequireEqual(t, exitCode, 1)
	ktest.RequireEqual(t, stderr, "")
	ktest.RequireStringContains(t, stdout, `"kind": "compile"`)
	ktest.RequireStringContains(t, stdout, "strict type mode")
}
