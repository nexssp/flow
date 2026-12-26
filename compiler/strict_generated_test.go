package compiler_test

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

func TestWithStrictValidationValidatesTypedRequests(t *testing.T) {
	type request struct {
		Name string `json:"name" validate:"required"`
	}
	typed := action.New("test.typed", func(_ context.Context, in request) (request, error) {
		return in, nil
	}).Build()

	ctx := compiler.WithStrict(context.Background())
	if _, err := action.InvokeAny(ctx, compiler.WithStrictValidation(ctx, typed), request{}); err == nil {
		t.Fatal("strict context must reject a missing required field")
	}
	if !compiler.IsStrictConfig(map[string]any{"config": map[string]string{"strict": "true"}}) {
		t.Fatal("strict=true was not detected")
	}
}
