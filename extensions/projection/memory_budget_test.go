package projection_test

import (
	"errors"
	"strings"
	"testing"

	exprfile "github.com/expr-lang/expr/file"

	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestProjectionMemoryBudgetHasActionableDiagnostic(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "plain projection",
			source: `{ values: map([1, 2, 3], #) }`,
		},
		{
			name: "projection with a source-local function",
			source: `@func budget.materialize() int = len(map([1, 2, 3], #))
{ count: budget.materialize() }`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := runner.BuildConfig(native.Bundles())
			if err != nil {
				t.Fatalf("BuildConfig: %v", err)
			}
			cfg.ExpressionMemoryBudget = 1

			const sourceName = "projection-memory-budget.nflow"
			_, err = runner.Execute(t.Context(), cfg, tc.source, sourceName, nil)
			if err == nil {
				t.Fatal("Execute succeeded, want projection memory-budget failure")
			}

			expressionErr := findExpressionMemoryBudgetError(err)
			if expressionErr == nil {
				t.Fatalf("error chain did not preserve expr memory-budget cause: %v", err)
			}
			if expressionErr.Line < 1 {
				t.Fatalf("expr error = %#v, want source-positioned memory budget error", expressionErr)
			}
			if !errors.Is(err, expressionErr) {
				t.Fatal("error chain does not retain the original expr error")
			}

			diagnostic, ok := runner.DiagnosticOf(err)
			if !ok {
				t.Fatal("execution error does not expose a Flow diagnostic")
			}
			if diagnostic.Code != "BadRequest" || diagnostic.Message != "projection expression exceeded its configured memory budget" || diagnostic.Stage != "run" {
				t.Fatalf("diagnostic = %#v, want concise projection budget failure at run stage", diagnostic)
			}
			if !strings.Contains(diagnostic.Hint, "runner.Config.ExpressionMemoryBudget") {
				t.Fatalf("diagnostic hint = %q, want ExpressionMemoryBudget guidance", diagnostic.Hint)
			}

			detail := runner.FormatErrorDetail(err, tc.source, sourceName, false)
			if !strings.Contains(detail, "BadRequest: projection expression exceeded its configured memory budget") ||
				!strings.Contains(detail, "hint: "+diagnostic.Hint) {
				t.Fatalf("formatted diagnostic omitted its concise message or hint:\n%s", detail)
			}
			if strings.Contains(detail, "memory budget exceeded") {
				t.Fatalf("formatted diagnostic leaked the low-level expr failure:\n%s", detail)
			}
		})
	}
}

func findExpressionMemoryBudgetError(err error) *exprfile.Error {
	if err == nil {
		return nil
	}
	var expressionError *exprfile.Error
	if errors.As(err, &expressionError) && expressionError != nil && expressionError.Message == "memory budget exceeded" {
		return expressionError
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			if expressionError := findExpressionMemoryBudgetError(cause); expressionError != nil {
				return expressionError
			}
		}
		return nil
	}
	return findExpressionMemoryBudgetError(errors.Unwrap(err))
}
