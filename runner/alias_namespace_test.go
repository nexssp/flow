package runner

import (
	"context"
	"iter"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

type resolverWithoutCatalog struct{ compiler.CapabilityResolver }

func TestExecutionResolver_MountRejectsCatalogBackedBaseCollision(t *testing.T) {
	cases := []struct {
		name string
		base action.Library
	}{
		{
			name: "action",
			base: action.Library{
				Name:    "base",
				Actions: []action.AnyAction{action.New("base.shared", func(_ context.Context, in any) (any, error) { return in, nil }).Build()},
			},
		},
		{
			name: "stream",
			base: action.Library{
				Name: "base",
				Sources: []action.AnyStreamAction{action.NewStream("base.shared", func(context.Context, struct{}) (iter.Seq2[int, error], error) {
					return nil, nil
				})},
			},
		},
		{
			name: "operator",
			base: action.Library{
				Name:      "base",
				Operators: []action.NamedOperator{action.NewSimpleOperator[int, int]("base.shared", nil)},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, err := compiler.NewDynamicResolver(tc.base)
			if err != nil {
				t.Fatal(err)
			}
			resolver, err := newExecutionResolver(base, nil)
			if err != nil {
				t.Fatal(err)
			}
			lib := action.Library{
				Name: "custom",
				Actions: []action.AnyAction{
					action.New("custom.first", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
					action.New("base.shared", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
				},
			}
			if err := resolver.Mount(lib); err == nil || !strings.Contains(err.Error(), "canonical collision") {
				t.Fatalf("expected collision error, got %v", err)
			}
			if _, ok := resolver.Action("custom.first"); ok {
				t.Fatal("invalid library partially committed its first action")
			}
			switch tc.name {
			case "action":
				if act, ok := resolver.Action("base.shared"); !ok || act.Describe().Name != "base.shared" {
					t.Fatal("base resolver action disappeared after rejected mount")
				}
			case "stream":
				if src, ok := resolver.Stream("base.shared"); !ok || src.Describe().Name != "base.shared" {
					t.Fatal("base resolver stream disappeared after rejected mount")
				}
			case "operator":
				if op, ok := resolver.Operator("base.shared"); !ok || op.Name != "base.shared" {
					t.Fatal("base resolver operator disappeared after rejected mount")
				}
			}
		})
	}
}

func TestExecutionResolver_MountRejectsCollisionsWithoutPartialCommit(t *testing.T) {
	t.Parallel()
	baseAction := action.New("base.shared", func(_ context.Context, in any) (any, error) { return in, nil }).Build()
	base, err := compiler.NewDynamicResolver(action.Library{Name: "base", Actions: []action.AnyAction{baseAction}})
	if err != nil {
		t.Fatal(err)
	}
	hook := action.AnyHook{Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
		return ctx, nil
	}}
	wrapped, err := newExecutionResolver(resolverWithoutCatalog{CapabilityResolver: base}, []action.AnyHook{hook})
	if err != nil {
		t.Fatal(err)
	}
	resolver, ok := wrapped.(*executionResolver)
	if !ok {
		t.Fatalf("newExecutionResolver returned %T, want *executionResolver", wrapped)
	}
	lib := action.Library{
		Name: "custom",
		Actions: []action.AnyAction{
			action.New("custom.first", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
			action.New("base.shared", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
		},
	}
	if err := resolver.Mount(lib); err == nil || !strings.Contains(err.Error(), "canonical collision") {
		t.Fatalf("expected collision error, got %v", err)
	}
	if _, ok := resolver.Action("custom.first"); ok {
		t.Fatal("invalid library partially committed its first action")
	}
	if act, ok := resolver.Action("base.shared"); !ok || act.Describe().Name != "base.shared" {
		t.Fatal("base resolver action disappeared after rejected mount")
	}
}

func TestExecutionResolver_MountRejectsCataloglessStreamAndOperatorCollisions(t *testing.T) {
	cases := []struct {
		name string
		base action.Library
	}{
		{
			name: "stream",
			base: action.Library{
				Name: "base",
				Sources: []action.AnyStreamAction{action.NewStream("base.shared", func(context.Context, struct{}) (iter.Seq2[int, error], error) {
					return nil, nil
				})},
			},
		},
		{
			name: "operator",
			base: action.Library{
				Name:      "base",
				Operators: []action.NamedOperator{action.NewSimpleOperator[int, int]("base.shared", nil)},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, err := compiler.NewDynamicResolver(tc.base)
			if err != nil {
				t.Fatal(err)
			}
			wrapped, err := newExecutionResolver(resolverWithoutCatalog{CapabilityResolver: base}, nil)
			if err != nil {
				t.Fatal(err)
			}
			resolver, ok := wrapped.(*executionResolver)
			if !ok {
				t.Fatalf("newExecutionResolver returned %T, want *executionResolver", wrapped)
			}
			lib := action.Library{
				Name: "custom",
				Actions: []action.AnyAction{
					action.New("custom.first", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
					action.New("base.shared", func(_ context.Context, in any) (any, error) { return in, nil }).Build(),
				},
			}
			if err := resolver.Mount(lib); err == nil || !strings.Contains(err.Error(), "canonical collision") {
				t.Fatalf("expected collision error, got %v", err)
			}
			if _, ok := resolver.Action("custom.first"); ok {
				t.Fatal("invalid library partially committed its first action")
			}
			switch tc.name {
			case "stream":
				if src, ok := resolver.Stream("base.shared"); !ok || src.Describe().Name != "base.shared" {
					t.Fatal("base resolver stream disappeared after rejected mount")
				}
			case "operator":
				if op, ok := resolver.Operator("base.shared"); !ok || op.Name != "base.shared" {
					t.Fatal("base resolver operator disappeared after rejected mount")
				}
			}
		})
	}
}
