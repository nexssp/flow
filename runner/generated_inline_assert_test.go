package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
)

func TestNewGeneratedInlineAssert(t *testing.T) {
	equals := func(want int) func(map[string]any) (any, error) {
		return func(environment map[string]any) (any, error) {
			return environment["amount"] == want, nil
		}
	}
	t.Run("passes and preserves input", func(t *testing.T) {
		guard := NewGeneratedInlineAssert("amount == 4", equals(4), "", "", nil)
		input := map[string]any{"amount": 4}
		output, err := action.InvokeAny(t.Context(), guard, input)
		if err != nil || output == nil {
			t.Fatalf("inline assert pass: output=%#v err=%v", output, err)
		}
	})
	t.Run("static message", func(t *testing.T) {
		guard := NewGeneratedInlineAssert("amount == 4", equals(4), "amount must be four", "", nil)
		_, err := action.InvokeAny(t.Context(), guard, map[string]any{"amount": 1})
		if err == nil || xerr.KindFrom(err) != xerr.KindValidation || !strings.Contains(err.Error(), "amount must be four") {
			t.Fatalf("inline assert error = %v, want Validation with static message", err)
		}
	})
	t.Run("message expression", func(t *testing.T) {
		guard := NewGeneratedInlineAssert("amount == 4", equals(4), "", "message", func(environment map[string]any) (any, error) {
			return fmt.Sprintf("got %v", environment["amount"]), nil
		})
		_, err := action.InvokeAny(t.Context(), guard, map[string]any{"amount": "wrong"})
		if err == nil || !strings.Contains(err.Error(), "got wrong") {
			t.Fatalf("inline assert error = %v, want message expression result", err)
		}
	})
	t.Run("non-bool and evaluation error", func(t *testing.T) {
		guard := NewGeneratedInlineAssert("bad", func(map[string]any) (any, error) {
			return "not-bool", nil
		}, "", "", nil)
		_, err := action.InvokeAny(t.Context(), guard, map[string]any{})
		if err == nil || !strings.Contains(err.Error(), `returned string, want bool`) {
			t.Fatalf("inline assert error = %v, want non-bool diagnostic", err)
		}
		guard = NewGeneratedInlineAssert("broken", func(map[string]any) (any, error) {
			return nil, errors.New("exploded")
		}, "", "", nil)
		_, err = action.InvokeAny(context.Background(), guard, map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "could not be evaluated: exploded") {
			t.Fatalf("inline assert error = %v, want evaluation diagnostic", err)
		}
	})
}

func TestNewGeneratedInlineAssertStructEnvironmentMatchesBuildEnv(t *testing.T) {
	type amountInput struct {
		Amount int
	}
	input := amountInput{Amount: 3}
	sourceEnvironment := compiler.BuildEnv(input)
	if _, exists := sourceEnvironment["amount"]; exists {
		t.Fatal("source BuildEnv unexpectedly exposes bare struct field amount")
	}
	guard := NewGeneratedInlineAssert("amount > 0", func(environment map[string]any) (any, error) {
		_, exists := environment["amount"]
		return exists, nil
	}, "", "", nil)
	if _, err := action.InvokeAny(t.Context(), guard, input); err == nil || !strings.Contains(err.Error(), "evaluated false") {
		t.Fatalf("inline assert struct error = %v, want a false condition (bare struct field is not exposed, matching source BuildEnv)", err)
	}
}
