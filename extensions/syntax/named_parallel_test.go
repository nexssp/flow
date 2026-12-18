package syntax

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
)

func TestNamedParallelIsolatesMutableInputPerBranch(t *testing.T) {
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
	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatalf("create resolver: %v", err)
	}
	if err := resolver.Mount(action.Library{
		Name:    "parallel-isolation-test",
		Actions: []action.AnyAction{mutate, observe},
	}); err != nil {
		t.Fatalf("mount test actions: %v", err)
	}
	parser := compiler.NewParserWithPrimaries(
		t.Context(),
		compiler.NewOperatorTable(Bundle(nil).Operators...),
		compiler.NewPrimaryExtensionTable(Bundle(nil).Primaries...),
		"parallel { mutate: test.mutate, observe: test.observe }",
	)
	expr, err := parser.Parse()
	if err != nil {
		t.Fatalf("parse parallel expression: %v", err)
	}
	if err := expr.Analyze(resolver); err != nil {
		t.Fatalf("analyze parallel expression: %v", err)
	}
	program, err := compiler.Build(t.Context(), resolver, nil, expr)
	if err != nil {
		t.Fatalf("build parallel expression: %v", err)
	}
	input := map[string]any{
		"nested": map[string]any{"status": "original"},
		"items":  []any{map[string]any{"status": "original"}},
	}
	output, err := action.InvokeAny(t.Context(), program, input)
	if err != nil {
		t.Fatalf("invoke parallel expression: %v", err)
	}
	want := map[string]any{
		"mutate": "changed",
		"observe": map[string]any{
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

func TestNamedParallelConcurrentBranchWritesAreIsolated(t *testing.T) {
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
	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatalf("create resolver: %v", err)
	}
	if err := resolver.Mount(action.Library{
		Name: "parallel-race-test",
		Actions: []action.AnyAction{
			write("test.write_left", 1),
			write("test.write_right", 2),
		},
	}); err != nil {
		t.Fatalf("mount test actions: %v", err)
	}
	parser := compiler.NewParserWithPrimaries(
		t.Context(),
		compiler.NewOperatorTable(Bundle(nil).Operators...),
		compiler.NewPrimaryExtensionTable(Bundle(nil).Primaries...),
		"parallel { left: test.write_left, right: test.write_right }",
	)
	expr, err := parser.Parse()
	if err != nil {
		t.Fatalf("parse parallel expression: %v", err)
	}
	if err := expr.Analyze(resolver); err != nil {
		t.Fatalf("analyze parallel expression: %v", err)
	}
	program, err := compiler.Build(t.Context(), resolver, nil, expr)
	if err != nil {
		t.Fatalf("build parallel expression: %v", err)
	}
	close(start)
	input := map[string]any{"values": []int{0}}
	if _, err := action.InvokeAny(t.Context(), program, input); err != nil {
		t.Fatalf("invoke parallel expression: %v", err)
	}
	values, ok := reflect.TypeAssert[[]int](reflect.ValueOf(input["values"]))
	if !ok || len(values) == 0 {
		t.Fatalf("caller values input type = %T, want non-empty []int", input["values"])
	}
	if got := values[0]; got != 0 {
		t.Fatalf("caller slice input = %d, want 0", got)
	}
}

func TestNamedParallel_FirstErrorUsesSourceOrder(t *testing.T) {
	t.Parallel()

	bundle := Bundle(nil)
	parser := compiler.NewParserWithPrimaries(
		t.Context(),
		compiler.NewOperatorTable(bundle.Operators...),
		compiler.NewPrimaryExtensionTable(bundle.Primaries...),
		`parallel { first: test.fail_first, second: test.fail_second }`,
	)
	expr, err := parser.Parse()
	if err != nil {
		t.Fatalf("parse parallel expression: %v", err)
	}

	secondFinished := make(chan struct{})
	first := action.New("test.fail_first", func(context.Context, any) (any, error) {
		<-secondFinished
		return nil, errors.New("first failure")
	}).Build()
	second := action.New("test.fail_second", func(context.Context, any) (any, error) {
		close(secondFinished)
		return nil, errors.New("second failure")
	}).Build()
	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		t.Fatalf("create resolver: %v", err)
	}
	if err := resolver.Mount(action.Library{
		Name:    "parallel-test",
		Actions: []action.AnyAction{first, second},
	}); err != nil {
		t.Fatalf("mount test actions: %v", err)
	}
	if err := expr.Analyze(resolver); err != nil {
		t.Fatalf("analyze parallel expression: %v", err)
	}
	program, err := compiler.Build(t.Context(), resolver, nil, expr)
	if err != nil {
		t.Fatalf("build parallel expression: %v", err)
	}
	_, err = action.InvokeAny(t.Context(), program, nil)
	if err == nil {
		t.Fatal("parallel invocation succeeded; want branch error")
	}
	message := err.Error()
	if !strings.Contains(message, "parallel branch [first] failed") || !strings.Contains(message, "first failure") {
		t.Fatalf("parallel error = %v, want the first source branch's error", err)
	}
	if strings.Contains(message, "parallel branch [second] failed") {
		t.Fatalf("parallel error = %v, want first branch's error rather than second branch's error", err)
	}
}
