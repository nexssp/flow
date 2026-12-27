package runner_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/runner"
)

func TestNewGeneratedDynamicIfEvaluatesOnceAndRunsOnlySelectedBranch(t *testing.T) {
	for _, condition := range []bool{true, false} {
		t.Run(map[bool]string{true: "true", false: "false"}[condition], func(t *testing.T) {
			conditionCalls, thenCalls, elseCalls := 0, 0, 0
			thenBranch := action.New("then", func(_ context.Context, _ any) (any, error) {
				thenCalls++
				return "then", nil
			}).Build()
			elseBranch := action.New("else", func(_ context.Context, _ any) (any, error) {
				elseCalls++
				return "else", nil
			}).Build()
			generated := runner.NewGeneratedDynamicIf(func(environment map[string]any) (any, error) {
				conditionCalls++
				return runner.GeneratedIfConditionPath(environment, "input", "condition")
			}, runner.GeneratedPosition{File: "dynamic-if.nflow", Line: 2, Col: 5}, thenBranch, elseBranch)

			input := map[string]any{"condition": condition}
			output, err := action.InvokeAny(t.Context(), generated, input)
			if err != nil {
				t.Fatalf("invoke generated if: %v", err)
			}
			want := "else"
			if condition {
				want = "then"
			}
			if output != want {
				t.Fatalf("generated if output = %#v, want %q", output, want)
			}
			if conditionCalls != 1 {
				t.Fatalf("condition calls = %d, want 1", conditionCalls)
			}
			if condition && (thenCalls != 1 || elseCalls != 0) || !condition && (thenCalls != 0 || elseCalls != 1) {
				t.Fatalf("branch calls then=%d else=%d for condition %t", thenCalls, elseCalls, condition)
			}
		})
	}
}

func TestNewGeneratedDynamicIfStrictBoolAndNoElsePassthrough(t *testing.T) {
	input := map[string]any{"condition": "true", "keep": "unchanged"}
	thenCalls := 0
	thenBranch := action.New("then", func(_ context.Context, value any) (any, error) {
		thenCalls++
		return value, nil
	}).Build()
	generated := runner.NewGeneratedDynamicIf(func(environment map[string]any) (any, error) {
		return runner.GeneratedIfConditionPath(environment, "input", "condition")
	}, runner.GeneratedPosition{File: "dynamic-if.nflow", Line: 4, Col: 5}, thenBranch, nil)

	_, err := action.InvokeAny(t.Context(), generated, input)
	if err == nil {
		t.Fatal("generated if accepted a string condition; want strict bool validation")
	}
	if got := xerr.KindFrom(err); got != xerr.KindValidation {
		t.Fatalf("error kind = %q, want %q: %v", got, xerr.KindValidation, err)
	}
	if !strings.Contains(err.Error(), "if: condition must return bool, got string") {
		t.Fatalf("error = %v, want strict boolean condition diagnostic", err)
	}
	var positioned interface {
		GeneratedPosition() runner.GeneratedPosition
	}
	if !errors.As(err, &positioned) {
		t.Fatalf("error = %v, want structured generated source position", err)
	}
	if got, want := positioned.GeneratedPosition(), (runner.GeneratedPosition{File: "dynamic-if.nflow", Line: 4, Col: 5}); got != want {
		t.Fatalf("generated error position = %#v, want %#v", got, want)
	}
	if thenCalls != 0 {
		t.Fatalf("then branch calls = %d, want 0 after invalid condition", thenCalls)
	}

	falseAction := runner.NewGeneratedDynamicIf(func(map[string]any) (any, error) {
		return false, nil
	}, runner.GeneratedPosition{}, thenBranch, nil)
	output, err := action.InvokeAny(t.Context(), falseAction, input)
	if err != nil {
		t.Fatalf("invoke false generated if without else: %v", err)
	}
	if !reflect.DeepEqual(output, input) {
		t.Fatalf("false if without else output = %#v, want unchanged input %#v", output, input)
	}
	if thenCalls != 0 {
		t.Fatalf("then branch calls after false/no-else = %d, want 0", thenCalls)
	}
}

func TestNewGeneratedDynamicIfPreservesConditionCause(t *testing.T) {
	cause := errors.New("condition path failed")
	thenBranch := action.New("then", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	generated := runner.NewGeneratedDynamicIf(func(map[string]any) (any, error) {
		return nil, cause
	}, runner.GeneratedPosition{File: "dynamic-if.nflow", Line: 8, Col: 3}, thenBranch, nil)

	_, err := action.InvokeAny(t.Context(), generated, map[string]any{})
	if err == nil {
		t.Fatal("generated if swallowed its condition evaluation error")
	}
	if got := xerr.KindFrom(err); got != xerr.KindValidation {
		t.Fatalf("error kind = %q, want %q: %v", got, xerr.KindValidation, err)
	}
	validationErr, ok := errors.AsType[*xerr.AppError](err)
	if !ok || !errors.Is(validationErr.Cause, cause) {
		t.Fatalf("validation cause = %v, want original condition error %v", validationErr.Cause, cause)
	}
	if !strings.Contains(err.Error(), "if: condition evaluation failed") {
		t.Fatalf("error = %v, want condition evaluation diagnostic", err)
	}
}

func TestNewGeneratedDynamicIfUnpacksStructInputFields(t *testing.T) {
	type actionOutput struct {
		OK    bool   `json:"ok"`
		Value string `json:"value"`
	}
	for _, want := range []bool{true, false} {
		thenBranch := action.New("then", func(_ context.Context, _ any) (any, error) { return "then", nil }).Build()
		elseBranch := action.New("else", func(_ context.Context, _ any) (any, error) { return "else", nil }).Build()
		generated := runner.NewGeneratedDynamicIf(func(environment map[string]any) (any, error) {
			return runner.GeneratedIfConditionPath(environment, "ok")
		}, runner.GeneratedPosition{File: "struct-if.nflow", Line: 2, Col: 5}, thenBranch, elseBranch)
		output, err := action.InvokeAny(t.Context(), generated, actionOutput{OK: want, Value: "yes"})
		if err != nil {
			t.Fatalf("invoke generated if on struct output: %v", err)
		}
		expected := "else"
		if want {
			expected = "then"
		}
		if output != expected {
			t.Fatalf("generated if output = %#v, want %q", output, expected)
		}
	}
}

func TestNewGeneratedDynamicIfReferencingOnlyMaterializesRequestedFields(t *testing.T) {
	type actionOutput struct {
		OK       bool   `json:"ok"`
		Unused   string `json:"unused"`
		SnakeKey bool   `json:"snake_key"`
	}
	thenBranch := action.New("then", func(_ context.Context, _ any) (any, error) { return "then", nil }).Build()
	elseBranch := action.New("else", func(_ context.Context, _ any) (any, error) { return "else", nil }).Build()

	t.Run("struct", func(t *testing.T) {
		generated := runner.NewGeneratedDynamicIfReferencing(func(environment map[string]any) (any, error) {
			if _, exists := environment["unused"]; exists {
				t.Fatalf("unreferenced struct field was materialized: %#v", environment)
			}
			return runner.GeneratedIfConditionPath(environment, "snake_key")
		}, []string{"snake_key"}, runner.GeneratedPosition{File: "struct-if.nflow", Line: 2, Col: 5}, thenBranch, elseBranch)
		output, err := action.InvokeAny(t.Context(), generated, actionOutput{OK: true, Unused: "no", SnakeKey: true})
		if err != nil {
			t.Fatalf("invoke generated if on struct output: %v", err)
		}
		if output != "then" {
			t.Fatalf("generated if output = %#v, want then", output)
		}
	})

	t.Run("map", func(t *testing.T) {
		generated := runner.NewGeneratedDynamicIfReferencing(func(environment map[string]any) (any, error) {
			if _, exists := environment["unused"]; exists {
				t.Fatalf("unreferenced map key was materialized: %#v", environment)
			}
			return runner.GeneratedIfConditionPath(environment, "wanted")
		}, []string{"wanted"}, runner.GeneratedPosition{File: "map-if.nflow", Line: 2, Col: 5}, thenBranch, elseBranch)
		output, err := action.InvokeAny(t.Context(), generated, map[string]any{"wanted": true, "unused": "no"})
		if err != nil {
			t.Fatalf("invoke generated if on map input: %v", err)
		}
		if output != "then" {
			t.Fatalf("generated if output = %#v, want then", output)
		}
	})
}
