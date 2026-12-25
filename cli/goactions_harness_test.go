package cli_test

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoActionSourceRunsUseCachedHarnessForBothFileSyntaxes(t *testing.T) {
	if testing.Short() {
		t.Skip("source-mode Go-action harness smoke test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	flowPath := filepath.Join(flowRoot, "extensions", "goactions", "nflows", "basic.nflow")
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")
	payload := `{"name":"  Ada   Lovelace ","email":" ADA@Example.COM "}`

	first := runNflowWithHarnessCache(t, goBin, flowRoot, cacheDir, "run", flowPath, payload, "--json")
	for _, expected := range []string{"runner ready", "Ada Lovelace", "ada@example.com", "21"} {
		if !strings.Contains(first, expected) {
			t.Fatalf("`nflow run <file>` output is missing %q:\n%s", expected, first)
		}
	}

	second := runNflowWithHarnessCache(t, goBin, flowRoot, cacheDir, flowPath, payload, "--json")
	for _, expected := range []string{"using cached runner", "Ada Lovelace", "ada@example.com", "21"} {
		if !strings.Contains(second, expected) {
			t.Fatalf("`nflow <file>` output is missing %q:\n%s", expected, second)
		}
	}
}

func runNflowWithHarnessCache(t *testing.T, goBin, flowRoot, cacheDir string, args ...string) string {
	t.Helper()
	// #nosec G204 -- test arguments are fixed by this test.
	cmd := exec.CommandContext(t.Context(), goBin, append([]string{"run", "./cmd/nflow"}, args...)...)
	cmd.Dir = flowRoot
	cmd.Env = replaceTestEnv(cmd.Environ(), "NFLOW_HARNESS_CACHE", cacheDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("nflow %v failed: %v\n--- stdout ---\n%s\n--- stderr ---\n%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.String() + stderr.String()
}

func replaceTestEnv(env []string, name, value string) []string {
	prefix := name + "="
	updated := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !found {
				updated = append(updated, prefix+value)
				found = true
			}
			continue
		}
		updated = append(updated, entry)
	}
	if !found {
		updated = append(updated, prefix+value)
	}
	return updated
}
