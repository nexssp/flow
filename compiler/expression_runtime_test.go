package compiler

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestExpressionMemoryBudgetUsesFlowDefault(t *testing.T) {
	t.Parallel()

	for name, ctx := range map[string]context.Context{
		"nil context":   nil,
		"plain context": context.Background(),
		"zero override": WithExpressionMemoryBudget(context.Background(), 0),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := ExpressionMemoryBudgetFromContext(ctx); got != DefaultExpressionMemoryBudget {
				t.Fatalf("budget = %d, want Flow default %d", got, DefaultExpressionMemoryBudget)
			}
		})
	}

	const override uint = 4096
	ctx := WithExpressionMemoryBudget(context.Background(), override)
	if got := ExpressionMemoryBudgetFromContext(ctx); got != override {
		t.Fatalf("budget = %d, want explicit override %d", got, override)
	}
}

func TestRunExpressionRejectsNilProgram(t *testing.T) {
	t.Parallel()

	if _, err := RunExpression(context.Background(), nil, nil); err == nil || err.Error() != "expression program is unavailable" {
		t.Fatalf("RunExpression with nil program error = %v, want unavailable-program error", err)
	}
}

func TestRunExpressionHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	program, err := CompileExpression("40 + 2")
	if err != nil {
		t.Fatalf("compile expression: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := RunExpression(ctx, program, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunExpression with canceled context error = %v, want context.Canceled", err)
	}
}

func TestRunExpressionEnforcesMemoryBudget(t *testing.T) {
	t.Parallel()

	program, err := CompileExpression("map([1, 2, 3], #)")
	if err != nil {
		t.Fatalf("compile expression: %v", err)
	}
	ctx := WithExpressionMemoryBudget(context.Background(), 1)

	if _, err := RunExpression(ctx, program, nil); err == nil || !strings.Contains(err.Error(), "memory budget exceeded") {
		t.Fatalf("RunExpression budget error = %v, want memory budget exceeded", err)
	}
}
