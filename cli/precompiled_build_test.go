package cli

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCLIBuildPrecompiledRunsDocumentedLiteralExample(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled CLI build integration test in short mode")
	}
	workDir := t.TempDir()
	flowPath := filepath.Join("..", "docs", "examples", "precompiled-literals.nflow")
	binaryName := "generated-flow"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(workDir, binaryName)
	inv, err := newNativeInvocation(nil, nil)
	if err != nil {
		t.Fatalf("newNativeInvocation: %v", err)
	}
	code := runInvocation(t.Context(), inv, func(ctx context.Context) int {
		return runCLI(ctx, inv, []string{"build", flowPath, "--precompiled", "-o", binaryPath})
	})
	if code != 0 {
		t.Fatalf("nflow build --precompiled exit code = %d", code)
	}
	cmd := exec.CommandContext(t.Context(), binaryPath, "--json")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated executable failed: %v\noutput:\n%s", err, output)
	}
	var result map[string]any
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("decode documented example output: %v\noutput:\n%s", err, output)
	}
	value, ok := result["value"].(map[string]any)
	if !ok || value["count"] != float64(3.5) {
		t.Fatalf("documented example value = %#v, want literal count 3.5", result["value"])
	}
}
