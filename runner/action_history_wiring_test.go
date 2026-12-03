package runner_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nexssp/flow/runner"
)

func TestRunSourceMarksActionAssertionsUnavailableAfterHistoryTruncation(t *testing.T) {
	cfg := observerTestConfig(t)

	var source strings.Builder
	source.WriteString("@assert: result == \"ok\"\n@assert: len(actions) == 257\n\"ok\"")
	for range 257 {
		source.WriteString("\n  -> probe.echo")
	}
	var stdout, stderr bytes.Buffer
	code := runner.RunSource(t.Context(), cfg, source.String(), "action-history-truncated.nflow", nil, runner.Opts{
		Verbosity: 1,
		Stdout:    &stdout,
		Stderr:    &stderr,
	})
	if code != 1 {
		t.Fatalf("RunSource returned %d, want an unavailable-action assertion failure; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "✓ result == \"ok\"") {
		t.Fatalf("result-only assertion did not run successfully:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "unavailable: action history exceeded the observer retention limit") {
		t.Fatalf("action-dependent assertion did not report truncated history:\n%s", stderr.String())
	}
}

func TestRunSourceCollectsActionAssertionsWithoutVerbosity(t *testing.T) {
	cfg := observerTestConfig(t)
	var stdout, stderr bytes.Buffer
	code := runner.RunSource(t.Context(), cfg,
		"@assert: len(actions) == 1\n\"ok\"\n  -> probe.echo",
		"action-history-quiet.nflow", nil, runner.Opts{
			Stdout: &stdout,
			Stderr: &stderr,
		},
	)
	if code != 0 {
		t.Fatalf("RunSource returned %d with a satisfied action-history assertion; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestRunSourceVerbosePreprocessErrorDoesNotPanic(t *testing.T) {
	cfg := observerTestConfig(t)
	var stdout, stderr bytes.Buffer
	code := runner.RunSource(t.Context(), cfg, "@assert:\n\"ok\"", "invalid-assert.nflow", nil, runner.Opts{
		Verbosity: 1,
		Stdout:    &stdout,
		Stderr:    &stderr,
	})
	if code == 0 || !strings.Contains(stderr.String(), "expression is required") {
		t.Fatalf("RunSource returned %d; expected a positioned assertion preprocessing error, stderr=%s", code, stderr.String())
	}
}
