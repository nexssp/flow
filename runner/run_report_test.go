package runner

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunReportHandlesNilObservers(t *testing.T) {
	execution := Execution{Output: map[string]any{"ok": true}}
	var stdout, verbose bytes.Buffer
	printRunSourceSuccess(execution, &stdout, &verbose, 1, true, nil)
	if !strings.Contains(verbose.String(), "compile:") || !strings.Contains(verbose.String(), "run:") {
		t.Fatalf("source verbose output = %q, want compile and run timings", verbose.String())
	}
	stdout.Reset()
	verbose.Reset()
	printRunGeneratedSuccess(execution, &stdout, &verbose, 1, true, nil)
	if !strings.Contains(verbose.String(), "program:") {
		t.Fatalf("generated verbose output = %q, want program timing", verbose.String())
	}
	if !strings.Contains(stdout.String(), `{"ok":true}`) {
		t.Fatalf("generated stdout = %q, want JSON output", stdout.String())
	}
}
