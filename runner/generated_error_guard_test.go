package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

func TestNewGeneratedErrorGuardSelectsByKindAndElse(t *testing.T) {
	t.Parallel()

	protected := func(err error) action.AnyAction {
		return action.New("test.protected", func(context.Context, any) (any, error) {
			return nil, err
		}).Build()
	}
	handler := func(label string) action.AnyAction {
		return action.New("test.handler."+label, func(context.Context, any) (any, error) {
			return label, nil
		}).Build()
	}
	cases := []GeneratedErrorGuardCase{
		{Kind: xerr.KindValidation, Action: handler("validation")},
		{Kind: xerr.KindTimeout, Action: handler("timeout")},
		{Else: true, Action: handler("else")},
	}
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{name: "first kind", err: xerr.Validation("bad"), want: "validation"},
		{name: "second kind", err: xerr.Timeout("slow"), want: "timeout"},
		{name: "else", err: xerr.NotFound("missing"), want: "else"},
	} {
		t.Run(test.name, func(t *testing.T) {
			guard := NewGeneratedErrorGuard(GeneratedPosition{File: "guard.nflow", Line: 2, Col: 1}, protected(test.err), cases)
			output, err := action.InvokeAny(t.Context(), guard, map[string]any{})
			if err != nil {
				t.Fatalf("invoke generated guard: %v", err)
			}
			if output != test.want {
				t.Fatalf("generated guard output = %#v, want %q", output, test.want)
			}
		})
	}
}

func TestNewGeneratedErrorGuardPropagatesUnmatchedError(t *testing.T) {
	t.Parallel()

	primaryErr := xerr.NotFound("missing")
	protected := action.New("test.protected", func(context.Context, any) (any, error) {
		return nil, primaryErr
	}).Build()
	handler := action.New("test.handler", func(context.Context, any) (any, error) {
		return "handled", nil
	}).Build()
	guard := NewGeneratedErrorGuard(GeneratedPosition{File: "guard.nflow", Line: 2, Col: 1}, protected, []GeneratedErrorGuardCase{{Kind: xerr.KindValidation, Action: handler}})
	if _, err := action.InvokeAny(t.Context(), guard, map[string]any{}); !errors.Is(err, primaryErr) {
		t.Fatalf("unmatched generated guard error = %v, want original error", err)
	}
}
