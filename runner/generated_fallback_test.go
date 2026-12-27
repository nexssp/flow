package runner

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestNewGeneratedFallbackRunsFallbackOnlyWhenPrimaryFails(t *testing.T) {
	t.Parallel()

	primaryErr := errors.New("primary failed")
	var fallbackCalls atomic.Int32
	primary := action.New("test.primary", func(context.Context, any) (any, error) {
		return "primary", nil
	}).Build()
	fallback := action.New("test.fallback", func(context.Context, any) (any, error) {
		fallbackCalls.Add(1)
		return "fallback", nil
	}).Build()
	failedPrimary := action.New("test.failed_primary", func(context.Context, any) (any, error) {
		return nil, primaryErr
	}).Build()

	output, err := action.InvokeAny(t.Context(), NewGeneratedFallback(GeneratedPosition{File: "fallback.nflow", Line: 2, Col: 1}, primary, fallback), map[string]any{})
	if err != nil {
		t.Fatalf("primary success fallback: %v", err)
	}
	if output != "primary" || fallbackCalls.Load() != 0 {
		t.Fatalf("primary success output = %#v, fallback calls = %d; want primary and 0", output, fallbackCalls.Load())
	}
	output, err = action.InvokeAny(t.Context(), NewGeneratedFallback(GeneratedPosition{File: "fallback.nflow", Line: 2, Col: 1}, failedPrimary, fallback), map[string]any{})
	if err != nil {
		t.Fatalf("fallback after primary failure: %v", err)
	}
	if output != "fallback" || fallbackCalls.Load() != 1 {
		t.Fatalf("fallback output = %#v, fallback calls = %d; want fallback and 1", output, fallbackCalls.Load())
	}
}
