package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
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
	payload := `{"name":"  Ada   Lovelace ","enabled":true,"count":7,"ratio":1.75,"tags":[" Red ","BLUE "],"address":{"city":" Gdansk "},"items":[{"sku":" Widget ","quantity":2,"unit_price_cents":1250},{"sku":" Cable ","quantity":3,"unit_price_cents":400}],"timeout":"3s","status":"ready","optional_count":4,"metadata":{"active":true,"rank":2}}`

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
		"item_skus":      []any{"widget", "cable"},
		"total_cents":    float64(3700),
		"timeout":        float64(3_000_000_000),
		"status":         "ready",
		"optional_count": float64(4),
		"metadata":       map[string]any{"active": true, "rank": float64(2)},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("typed source-run output = %#v, want %#v", result, want)
	}

	item := `{"sku":"Widget","quantity":1,"unit_price_cents":9007199254740991}`
	accumulatedItems := strings.TrimSuffix(strings.Repeat(item+",", 1025), ",")
	accumulatedOverflowPayload := `{"name":"Ada","address":{"city":"Gdansk"},"items":[` + accumulatedItems + `],"status":"ready"}`
	failures := []struct {
		name, payload, wantError string
	}{
		{
			name:      "handler-error",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"ready","reject":true}`,
			wantError: "normalizeProfile: request rejected by input flag",
		},
		{
			name:      "output-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"ready","invalid_output":true}`,
			wantError: `field "display_name" is required`,
		},
		{
			name:      "input-status-validation",
			payload:   `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":100}],"status":"unknown"}`,
			wantError: "status",
		},
		{name: "missing-items", payload: `{"name":"Ada","address":{"city":"Gdansk"},"status":"ready"}`, wantError: "items"},
		{name: "empty-items", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[],"status":"ready"}`, wantError: "items"},
		{name: "missing-sku", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"quantity":1,"unit_price_cents":100}],"status":"ready"}`, wantError: "sku"},
		{name: "zero-quantity", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":0,"unit_price_cents":100}],"status":"ready"}`, wantError: "quantity"},
		{name: "negative-price", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":1,"unit_price_cents":-1}],"status":"ready"}`, wantError: "unit_price_cents"},
		{name: "line-total-overflow", payload: `{"name":"Ada","address":{"city":"Gdansk"},"items":[{"sku":"Widget","quantity":65535,"unit_price_cents":140739635871745}],"status":"ready"}`, wantError: "line total overflows int64"},
		{name: "accumulated-total-overflow", payload: accumulatedOverflowPayload, wantError: "accumulated total overflows int64"},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			_, stderr, err := runNflowWithHarnessCacheResultStdin(t, goBin, flowRoot, cacheDir, test.payload, "run", flowPath, "--json")
			if err == nil {
				t.Fatalf("source runner accepted invalid case %q", test.name)
			}
			if !strings.Contains(stderr, test.wantError) {
				t.Fatalf("source-run error %q does not contain %q", stderr, test.wantError)
			}
		})
	}
}

func TestGoActionInvoiceSourceRunHandlesNestedSliceDefaultsAndValidation(t *testing.T) {
	if testing.Short() {
		t.Skip("source-mode Go-action invoice integration test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	flowPath := filepath.Join(flowRoot, "extensions", "goactions", "nflows", "invoice.nflow")
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")
	payload := `{"invoice_id":" INV-42 ","lines":[{"sku":"S-1","quantity":2,"unit_price_cents":125,"product":{"name":"premium"}},{"sku":"S-2","product":{}}]}`
	stdout, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, payload, "--json")
	if err != nil {
		t.Fatalf("invoice source-run failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode invoice source-run output %q: %v", stdout, err)
	}
	want := map[string]any{
		"invoice_id": "INV-42",
		"lines": []any{
			map[string]any{"sku": "S-1", "quantity": float64(2), "unit_price_cents": float64(125), "product": map[string]any{"name": "premium"}},
			map[string]any{"sku": "S-2", "quantity": float64(1), "unit_price_cents": float64(100), "product": map[string]any{"name": "standard"}},
		},
		"total_cents": float64(350),
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("invoice source-run output = %#v, want %#v", result, want)
	}

	invalidPayload := `{"invoice_id":"INV-42","lines":[{"product":{}}]}`
	_, stderr, err = runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, invalidPayload, "--json")
	if err == nil || !strings.Contains(stderr, "sku") {
		t.Fatalf("invalid invoice source-run error = %v, stderr=%q; want actionable sku diagnostic", err, stderr)
	}
}

func TestIncludedGoActionsExecuteThroughSourceRunHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("included Go-action source-run integration test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")
	for _, test := range []struct {
		fixture string
		payload string
		want    []string
	}{
		{fixture: "included_action.nflow", payload: `{"text":"hello"}`, want: []string{`"length"`, `5`}},
		{fixture: "included_schema_root_handler.nflow", payload: `{"text":"hello"}`, want: []string{`"text"`, `"hello"`}},
		{fixture: "included_nested_schema_root_handler.nflow", payload: `{"name":"Ada","address":{"city":"Gdansk"}}`, want: []string{`"name"`, `"Ada"`, `"city"`, `"Gdansk"`}},
		{fixture: "included_schema_field_reference.nflow", payload: `{"profile":{"name":"Ada","address":{"city":"Gdansk"}}}`, want: []string{`"city"`, `"Gdansk"`}},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			flowPath := filepath.Join(flowRoot, "extensions", "goactions", "nflows", test.fixture)
			stdout, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, test.payload, "--json")
			if err != nil {
				t.Fatalf("included source-run failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
			}
			for _, expected := range test.want {
				if !strings.Contains(stdout, expected) {
					t.Errorf("included source-run output %q does not contain %q", stdout, expected)
				}
			}
		})
	}
}

func TestIncludedPipelineGoActionsExecuteThroughSourceRunHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("included-pipeline Go-action source-run integration test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	flowPath := filepath.Join(flowRoot, "extensions", "goactions", "nflows", "included_pipeline_diamond.nflow")
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")
	stdout, stderr, err := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "run", flowPath, `{"text":"hello"}`, "--json")
	if err != nil {
		t.Fatalf("included-pipeline source-run failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode included-pipeline source-run output %q: %v", stdout, err)
	}
	want := map[string]any{
		"included_left":        map[string]any{"length": float64(5)},
		"included_left_direct": map[string]any{"length": float64(5)},
		"included_right":       map[string]any{"length": float64(5)},
		"root":                 map[string]any{"length": float64(105)},
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("included-pipeline source-run output = %#v, want %#v", result, want)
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

func runNflowWithHarnessCacheResultStdin(t *testing.T, goBin, flowRoot, cacheDir, payload string, args ...string) (stdoutText, stderrText string, runErr error) {
	t.Helper()
	inputPath := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(inputPath, []byte(payload), 0o600); err != nil {
		t.Fatalf("write stdin payload: %v", err)
	}
	input, err := os.Open(inputPath)
	if err != nil {
		t.Fatalf("open stdin payload: %v", err)
	}
	defer input.Close()
	// #nosec G204 -- test arguments are fixed by this test.
	cmd := exec.CommandContext(t.Context(), goBin, append([]string{"run", "./cmd/nflow"}, args...)...)
	cmd.Dir = flowRoot
	cmd.Env = replaceTestEnv(cmd.Environ(), "NFLOW_HARNESS_CACHE", cacheDir)
	cmd.Stdin = input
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

func TestGoActionLintRejectsHandlerBodyTypeErrorsForSingleAndBatchTargets(t *testing.T) {
	if testing.Short() {
		t.Skip("Go-action lint type-check integration test; skipped in short mode")
	}
	goBin := requireTool(t, "go")
	flowRoot := flowModuleRoot(t)
	fixture := filepath.Join(flowRoot, "extensions", "goactions", "nflows", "handler_body_type_rejects.nflow")
	source, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read Go-action type-error fixture: %v", err)
	}
	const expectedMessage = `cannot use "not-an-int"`
	if !strings.Contains(string(source), "# @expect-go-compile-error "+expectedMessage) {
		t.Fatalf("fixture does not declare expected Go compile error %q", expectedMessage)
	}
	line := goActionFixtureLine(string(source), `return Output{Value: "not-an-int"}`)
	if line == 0 {
		t.Fatal("could not find invalid return expression in fixture")
	}
	cacheDir := filepath.Join(t.TempDir(), "harness-cache")

	stdout, stderr, runErr := runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "lint", fixture)
	if runErr == nil {
		t.Fatalf("single-file lint accepted invalid handler body\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	assertGoActionLintIssue(t, stdout, stderr, fixture, expectedMessage, line)

	batchDir := t.TempDir()
	batchFile, err := os.CreateTemp(batchDir, "handler_body_type_rejects-*.nflow")
	if err != nil {
		t.Fatalf("create batch-lint fixture: %v", err)
	}
	batchFixture := batchFile.Name()
	if _, err := batchFile.Write(source); err != nil {
		_ = batchFile.Close()
		t.Fatalf("write batch-lint fixture: %v", err)
	}
	if err := batchFile.Close(); err != nil {
		t.Fatalf("close batch-lint fixture: %v", err)
	}
	stdout, stderr, runErr = runNflowWithHarnessCacheResult(t, goBin, flowRoot, cacheDir, "lint", batchDir)
	if runErr == nil {
		t.Fatalf("batch lint accepted invalid handler body\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	assertGoActionLintIssue(t, stdout, stderr, batchFixture, expectedMessage, line)
}

func assertGoActionLintIssue(t *testing.T, stdout, stderr, flowPath, expectedMessage string, line int) {
	t.Helper()
	var issues []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Column  int    `json:"column"`
		Kind    string `json:"kind"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(stdout), &issues); err != nil {
		t.Fatalf("decode lint issues %q: %v\nstderr:\n%s", stdout, err, stderr)
	}
	if len(issues) != 1 {
		t.Fatalf("lint issues = %#v, want one source-positioned Go compile error\nstderr:\n%s", issues, stderr)
	}
	issue := issues[0]
	if issue.Kind != "compile" || filepath.Base(issue.File) != filepath.Base(flowPath) || issue.Line != line || !strings.Contains(issue.Message, expectedMessage) {
		t.Fatalf("lint issue = %#v, want compile error at %s:%d containing %q\nstderr:\n%s", issue, filepath.Base(flowPath), line, expectedMessage, stderr)
	}
}

func goActionFixtureLine(source, expression string) int {
	for lineNumber, text := range strings.Split(source, "\n") {
		if !strings.Contains(text, expression) {
			continue
		}
		return lineNumber + 1
	}
	return 0
}
