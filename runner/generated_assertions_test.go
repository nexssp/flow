package runner

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestRunGeneratedAssertionsPassAndFail(t *testing.T) {
	assertions := []GeneratedAssertion{
		{
			Source:   "ok == true",
			Position: compiler.Position{File: "sample.nflow", Line: 3},
			Evaluate: func(environment map[string]any) (any, error) {
				return environment["ok"] == true, nil
			},
		},
		{
			Source:   "count > 2",
			Position: compiler.Position{File: "sample.nflow", Line: 4},
			Evaluate: func(environment map[string]any) (any, error) {
				count, ok := environment["count"].(int)
				if !ok {
					return nil, errors.New("count is not an int")
				}
				return count > 2, nil
			},
		},
	}
	var passed bytes.Buffer
	code := RunGeneratedAssertionsContext(t.Context(), &passed, map[string]any{"ok": true, "count": 3}, 1, nil, true, assertions, 1)
	if code != 0 {
		t.Fatalf("RunGeneratedAssertionsContext returned %d, want 0; output:\n%s", code, passed.String())
	}
	for _, want := range []string{"🧪 ASSERTIONS (2)", "✓ ok == true", "✓ count > 2", "✓ all assertions passed"} {
		if !strings.Contains(passed.String(), want) {
			t.Fatalf("passing assertion output %q does not contain %q", passed.String(), want)
		}
	}

	var failed bytes.Buffer
	code = RunGeneratedAssertionsContext(t.Context(), &failed, map[string]any{"ok": false, "count": 1}, 1, nil, true, assertions, 0)
	if code != 1 {
		t.Fatalf("RunGeneratedAssertionsContext returned %d, want 1; output:\n%s", code, failed.String())
	}
	for _, want := range []string{"sample.nflow:3:", "ok == true", "(got false)", "sample.nflow:4:", "(got false)", "exit status: 1"} {
		if !strings.Contains(failed.String(), want) {
			t.Fatalf("failing assertion output %q does not contain %q", failed.String(), want)
		}
	}
}

func TestRunGeneratedAssertionsHandlesActionHistoryAndErrors(t *testing.T) {
	actionAssertion := GeneratedAssertion{
		Source:            "len(actions) > 0",
		Position:          compiler.Position{File: "sample.nflow", Line: 2},
		ReferencesActions: true,
		Evaluate: func(environment map[string]any) (any, error) {
			actions, _ := environment["actions"].([]string)
			return len(actions) > 0, nil
		},
	}
	var incomplete bytes.Buffer
	code := RunGeneratedAssertionsContext(t.Context(), &incomplete, map[string]any{"ok": true}, 1, nil, false, []GeneratedAssertion{actionAssertion}, 0)
	if code != 1 || !strings.Contains(incomplete.String(), "action history exceeded the observer retention limit") {
		t.Fatalf("incomplete action history: code=%d output=%q", code, incomplete.String())
	}
	var complete bytes.Buffer
	code = RunGeneratedAssertionsContext(t.Context(), &complete, map[string]any{"ok": true}, 1, []string{"runtime.noop"}, true, []GeneratedAssertion{actionAssertion}, 0)
	if code != 0 {
		t.Fatalf("complete action history code=%d output=%q", code, complete.String())
	}

	var errored bytes.Buffer
	code = RunGeneratedAssertionsContext(t.Context(), &errored, map[string]any{}, 1, nil, true, []GeneratedAssertion{{
		Source:   "broken()",
		Position: compiler.Position{File: "sample.nflow", Line: 2},
		Evaluate: func(map[string]any) (any, error) {
			return nil, errors.New("evaluation exploded")
		},
	}}, 0)
	if code != 1 || !strings.Contains(errored.String(), "(runtime: evaluation exploded)") {
		t.Fatalf("errored assertion: code=%d output=%q", code, errored.String())
	}
}
