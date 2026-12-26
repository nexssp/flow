package runner

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

func TestExecutionResolverMountLocalActionAliasShadowsOnlyWithinResolver(t *testing.T) {
	var hookCalls atomic.Int32
	base, err := compiler.NewDynamicResolver(action.Library{
		Name: "generated Go actions",
		Actions: []action.AnyAction{
			action.New("go.score", func(context.Context, any) (any, error) {
				return "root", nil
			}).Build(),
			action.New("left.go.score", func(context.Context, any) (any, error) {
				return "left", nil
			}).Build(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	hook := action.AnyHook{Before: func(ctx context.Context, _ any, _ *action.Meta) (context.Context, error) {
		hookCalls.Add(1)
		return ctx, nil
	}}
	wrapped, err := newExecutionResolver(base, []action.AnyHook{hook})
	if err != nil {
		t.Fatal(err)
	}
	resolver, ok := wrapped.(*executionResolver)
	if !ok {
		t.Fatalf("newExecutionResolver returned %T, want *executionResolver", wrapped)
	}

	included, ok := resolver.Action("left.go.score")
	if !ok {
		t.Fatal("generated included action left.go.score is unavailable")
	}
	alias := action.Dynamic(included).Name("go.score").Build()
	if err := resolver.MountLocalActionAlias(alias); err != nil {
		t.Fatalf("mount local action alias: %v", err)
	}

	local, ok := resolver.Action("go.score")
	if !ok {
		t.Fatal("local go.score alias is unavailable")
	}
	got, err := local.DoAny(t.Context(), nil)
	if err != nil {
		t.Fatalf("invoke local go.score alias: %v", err)
	}
	if got != "left" {
		t.Fatalf("local go.score result = %#v, want included result", got)
	}
	if got := hookCalls.Load(); got != 1 {
		t.Fatalf("resolver hook ran %d times through an alias, want once", got)
	}

	root, ok := base.Action("go.score")
	if !ok {
		t.Fatal("local alias mutated the base resolver")
	}
	got, err = root.DoAny(t.Context(), nil)
	if err != nil {
		t.Fatalf("invoke base go.score action: %v", err)
	}
	if got != "root" {
		t.Fatalf("base go.score result = %#v, want root result", got)
	}

	for _, lib := range resolver.sourceDeclarations() {
		for _, act := range lib.Actions {
			if name := act.Describe().Name; name == "go.score" {
				t.Fatalf("local-only alias %q was exported from the source module", name)
			}
		}
	}
}
