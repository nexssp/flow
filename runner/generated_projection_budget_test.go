package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

func requireBudgetError(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "memory budget") {
		t.Fatalf("error = %v, want memory budget error", err)
	}
}

func TestGeneratedProjectionRangeIsCheckedBeforeAllocation(t *testing.T) {
	budget := newGeneratedProjectionBudget(compiler.WithExpressionMemoryBudget(context.Background(), 100))
	_, err := budget.Range(1, 1_000_000_000_000)
	requireBudgetError(t, err)
	_, err = budget.Range(-1<<62, 1<<62)
	requireBudgetError(t, err)
	if _, err := budget.Range(1, 10); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratedProjectionBudgetIsCumulativeAndSharedWithFunctions(t *testing.T) {
	environment := map[string]any{generatedProjectionBudgetKey: &GeneratedProjectionBudget{limit: 10}}
	local := GeneratedProjectionFunctionEnvironment(environment)
	if _, err := GeneratedProjectionMeter(environment).Range(1, 6); err != nil {
		t.Fatal(err)
	}
	_, err := GeneratedProjectionMeter(local).Charge([]any{1, 2, 3, 4}, nil)
	requireBudgetError(t, err)
}
