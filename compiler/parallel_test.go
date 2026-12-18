package compiler

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestParallelExpr_DuplicateActionNamesHaveDeterministicGatherKeys(t *testing.T) {
	ctx := t.Context()
	resolver := mustResolver(t, action.Library{
		Name: "parallel-test",
		Actions: []action.AnyAction{
			action.New("test.echo", func(_ context.Context, input map[string]any) (any, error) {
				return input["value"], nil
			}).Build(),
			action.New("test.keep", func(_ context.Context, input map[string]any) (any, error) {
				return input["value"], nil
			}).Build(),
		},
	})

	ast, err := NewParserWithPrimaries(
		ctx,
		testTable(),
		DefaultPrimaryExtensions(),
		`( test.echo ( value: "first" ) & test.keep ( value: "solo" ) & test.echo ( value: "second" ) & test.echo ( value: "third" ) )`,
	).Parse()
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	program, err := Build(ctx, resolver, nil, ast)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	want := map[string]any{
		"test.echo#1": "first",
		"test.keep":   "solo",
		"test.echo#2": "second",
		"test.echo#3": "third",
	}
	for run := range 20 {
		output, invokeErr := action.InvokeAny(ctx, program, nil)
		if invokeErr != nil {
			t.Fatalf("InvokeAny run %d: %v", run+1, invokeErr)
		}
		got, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(output))
		if !ok {
			t.Fatalf("output type = %T, want map[string]any", output)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d output = %#v, want %#v", run+1, got, want)
		}
	}
}

func TestParallelExprIsolatesMutableInputPerBranch(t *testing.T) {
	ctx := t.Context()
	mutated := make(chan struct{})
	mutate := action.New("test.mutate", func(_ context.Context, input any) (any, error) {
		defer close(mutated)
		payload, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(input))
		if !ok {
			return nil, fmt.Errorf("test.mutate input type %T, want map[string]any", input)
		}
		nested, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(payload["nested"]))
		if !ok {
			return nil, fmt.Errorf("test.mutate nested input type %T, want map[string]any", payload["nested"])
		}
		items, ok := reflect.TypeAssert[[]any](reflect.ValueOf(payload["items"]))
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("test.mutate items input type %T, want non-empty []any", payload["items"])
		}
		item, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(items[0]))
		if !ok {
			return nil, fmt.Errorf("test.mutate first item type %T, want map[string]any", items[0])
		}
		nested["status"] = "changed"
		item["status"] = "changed"
		return "changed", nil
	}).Build()
	observe := action.New("test.observe", func(_ context.Context, input any) (any, error) {
		<-mutated
		payload, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(input))
		if !ok {
			return nil, fmt.Errorf("test.observe input type %T, want map[string]any", input)
		}
		nested, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(payload["nested"]))
		if !ok {
			return nil, fmt.Errorf("test.observe nested input type %T, want map[string]any", payload["nested"])
		}
		items, ok := reflect.TypeAssert[[]any](reflect.ValueOf(payload["items"]))
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("test.observe items input type %T, want non-empty []any", payload["items"])
		}
		item, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(items[0]))
		if !ok {
			return nil, fmt.Errorf("test.observe first item type %T, want map[string]any", items[0])
		}
		return map[string]any{
			"nested": nested["status"],
			"item":   item["status"],
		}, nil
	}).Build()
	resolver := mustResolver(t, action.Library{
		Name:    "parallel-isolation-test",
		Actions: []action.AnyAction{mutate, observe},
	})
	ast, err := NewParserWithPrimaries(
		ctx,
		testTable(),
		DefaultPrimaryExtensions(),
		"(test.mutate & test.observe)",
	).Parse()
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	program, err := Build(ctx, resolver, nil, ast)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	input := map[string]any{
		"nested": map[string]any{"status": "original"},
		"items":  []any{map[string]any{"status": "original"}},
	}
	output, err := action.InvokeAny(ctx, program, input)
	if err != nil {
		t.Fatalf("InvokeAny: %v", err)
	}
	want := map[string]any{
		"test.mutate": "changed",
		"test.observe": map[string]any{
			"nested": "original",
			"item":   "original",
		},
	}
	if !reflect.DeepEqual(output, want) {
		t.Fatalf("output = %#v, want %#v", output, want)
	}
	nested, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(input["nested"]))
	if !ok {
		t.Fatalf("caller nested input type = %T, want map[string]any", input["nested"])
	}
	if got := nested["status"]; got != "original" {
		t.Fatalf("caller nested input = %v, want original", got)
	}
	items, ok := reflect.TypeAssert[[]any](reflect.ValueOf(input["items"]))
	if !ok || len(items) == 0 {
		t.Fatalf("caller items input type = %T, want non-empty []any", input["items"])
	}
	item, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(items[0]))
	if !ok {
		t.Fatalf("caller first item type = %T, want map[string]any", items[0])
	}
	if got := item["status"]; got != "original" {
		t.Fatalf("caller slice input = %v, want original", got)
	}
}

func TestParallelExprConcurrentBranchWritesAreIsolated(t *testing.T) {
	ctx := t.Context()
	start := make(chan struct{})
	write := func(name string, value int) action.AnyAction {
		return action.New(name, func(_ context.Context, input any) (any, error) {
			<-start
			payload, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(input))
			if !ok {
				return nil, fmt.Errorf("%s input type %T, want map[string]any", name, input)
			}
			values, ok := reflect.TypeAssert[[]int](reflect.ValueOf(payload["values"]))
			if !ok || len(values) == 0 {
				return nil, fmt.Errorf("%s values input type %T, want non-empty []int", name, payload["values"])
			}
			values[0] = value
			return value, nil
		}).Build()
	}
	resolver := mustResolver(t, action.Library{
		Name: "parallel-race-test",
		Actions: []action.AnyAction{
			write("test.write_left", 1),
			write("test.write_right", 2),
		},
	})
	ast, err := NewParserWithPrimaries(
		ctx,
		testTable(),
		DefaultPrimaryExtensions(),
		"(test.write_left & test.write_right)",
	).Parse()
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	program, err := Build(ctx, resolver, nil, ast)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	close(start)
	input := map[string]any{"values": []int{0}}
	if _, err := action.InvokeAny(ctx, program, input); err != nil {
		t.Fatalf("InvokeAny: %v", err)
	}
	values, ok := reflect.TypeAssert[[]int](reflect.ValueOf(input["values"]))
	if !ok || len(values) == 0 {
		t.Fatalf("caller values input type = %T, want non-empty []int", input["values"])
	}
	if got := values[0]; got != 0 {
		t.Fatalf("caller slice input = %d, want 0", got)
	}
}

func TestParallelExpr_DirectValueBranchesPreserveLegacyConstGatherKeys(t *testing.T) {
	ctx := t.Context()
	resolver := mustResolver(t)
	expr := &ParallelExpr{Branches: []Expr{
		&ValueExpr{Value: &Value{Kind: ValueRef, Ref: "left"}},
		&ValueExpr{Value: &Value{Kind: ValueRef, Ref: "right"}},
	}}

	program, err := Build(ctx, resolver, nil, expr)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	output, err := action.InvokeAny(ctx, program, map[string]any{"left": "first", "right": "second"})
	if err != nil {
		t.Fatalf("InvokeAny: %v", err)
	}
	got, ok := reflect.TypeAssert[map[string]any](reflect.ValueOf(output))
	if !ok {
		t.Fatalf("output type = %T, want map[string]any", output)
	}
	want := map[string]any{"const#1": "first", "const#2": "second"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("output = %#v, want %#v", got, want)
	}
}
