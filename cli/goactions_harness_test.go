package cli_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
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

func TestGoActionSourceRunTypedFixtureAndFailures(t *testing.T) {
	if testing.Short() {
		t.Skip("source-mode Go-action typed-shape integration test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	flowPath := filepath.Join(flowRoot, "extensions", "goactions", "nflows", "typed_shapes.nflow")
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")
	payload := `{"name":"  Ada   Lovelace ","enabled":true,"count":7,"ratio":1.75,"tags":[" Red ","BLUE "],"address":{"city":" Gdansk "},"items":[{"label":" Widget ","units":2},{"label":" Cable ","units":3}],"timeout":"3s","status":"ready","optional_count":4,"metadata":{"active":true,"rank":2}}`

	stdout, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, payload, "--json")
	if err != nil {
		t.Fatalf("typed source-run failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode typed source-run output %q: %v", stdout, err)
	}
	want := map[string]any{
		"display_name":   "Ada Lovelace",
		"enabled":        true,
		"count":          float64(8),
		"ratio":          float64(3.5),
		"tags":           []any{"red", "blue"},
		"city":           "Gdansk",
		"item_labels":    []any{"widget", "cable"},
		"total_units":    float64(5),
		"timeout":        float64(3_000_000_000),
		"status":         "ready",
		"optional_count": float64(4),
		"metadata":       map[string]any{"active": true, "rank": float64(2)},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("typed source-run output = %#v, want %#v", result, want)
	}

	failures := []struct {
		name, payload, wantError string
	}{
		{
			name:      "handler-error",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[],"status":"ready","reject":true}`,
			wantError: "normalizeProfile: request rejected by input flag",
		},
		{
			name:      "output-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[],"status":"ready","invalid_output":true}`,
			wantError: `field "display_name" is required`,
		},
		{
			name:      "input-status-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[],"status":"unknown"}`,
			wantError: "status",
		},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			_, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, test.payload, "--json")
			if err == nil {
				t.Fatalf("source runner accepted invalid case %q", test.name)
			}
			if !strings.Contains(stderr, test.wantError) {
				t.Fatalf("source-run error %q does not contain %q", stderr, test.wantError)
			}
		})
	}
}

func runNflowWithHarnessCache(t *testing.T, goBin, flowRoot, cacheDir string, args ...string) string {
	t.Helper()
	stdout, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, args...)
	if err != nil {
		t.Fatalf("nflow %v failed: %v\n--- stdout ---\n%s\n--- stderr ---\n%s", args, err, stdout, stderr)
	}
	return stdout + stderr
}

func runNflowWithHarnessCacheResult(t *testing.T, goBin, flowRoot, cacheDir string, args ...string) (stdoutText, stderrText string, runErr error) {
	t.Helper()
	// #nosec G204 -- test arguments are fixed by this test.
	cmd := exec.CommandContext(t.Context(), goBin, append([]string{"run", "./cmd/nflow"}, args...)...)
	cmd.Dir = flowRoot
	cmd.Env = replaceTestEnv(cmd.Environ(), "NFLOW_HARNESS_CACHE", cacheDir)
	var stdoutBuffer, stderrBuffer bytes.Buffer
	cmd.Stdout = &stdoutBuffer
	cmd.Stderr = &stderrBuffer
	runErr = cmd.Run()
	return stdoutBuffer.String(), stderrBuffer.String(), runErr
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
