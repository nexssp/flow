package compiler

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"
)

func TestValueIsStaticLiteral(t *testing.T) {
	for _, test := range []struct {
		name  string
		value *Value
		want  bool
	}{
		{name: "nil is null", value: nil, want: true},
		{name: "string", value: &Value{Kind: ValueString, Str: "literal"}, want: true},
		{name: "number", value: &Value{Kind: ValueNumber, Num: 2.5}, want: true},
		{name: "boolean", value: &Value{Kind: ValueBool, Bool: true}, want: true},
		{name: "null", value: &Value{Kind: ValueNull}, want: true},
		{name: "nested map and slice", value: &Value{
			Kind: ValueMap,
			Map: []MapEntry{{
				Key: "items",
				Value: &Value{Kind: ValueSlice, Slice: []*Value{
					{Kind: ValueNumber, Num: 1},
					{Kind: ValueNull},
				}},
			}},
		}, want: true},
		{name: "resolved string reference", value: &Value{Kind: ValueString, Str: "runtime value", preserveString: true}},
		{name: "bare value", value: &Value{Kind: ValueBare, Str: "symbol"}},
		{name: "typed value", value: &Value{Kind: ValueTyped, Typed: 1}},
		{name: "reference", value: &Value{Kind: ValueRef, Ref: "input.name"}},
		{name: "expression", value: &Value{Kind: ValueExpression, Expression: "input.name"}},
		{name: "map spread", value: &Value{Kind: ValueMap, Spreads: []*Value{{Kind: ValueMap}}}},
		{name: "nested reference", value: &Value{Kind: ValueSlice, Slice: []*Value{{Kind: ValueRef, Ref: "input.name"}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.value.IsStaticLiteral(); got != test.want {
				t.Fatalf("IsStaticLiteral() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestMergeActionArgumentsPreservesFlowOverlaySemantics(t *testing.T) {
	input := map[string]any{"keep": "input", "replace": "old"}
	arguments := map[string]any{"replace": "explicit", "new": true}

	merged := MergeActionArguments(input, arguments, false)
	if got, want := merged, map[string]any{"keep": "input", "replace": "explicit", "new": true}; !equalAnyMap(got, want) {
		t.Fatalf("MergeActionArguments() = %#v, want %#v", got, want)
	}
	merged["keep"] = "changed"
	if input["keep"] != "input" {
		t.Fatalf("mutating the fresh request changed the original input: %#v", input)
	}

	isolated := MergeActionArguments(input, arguments, true)
	if got, want := isolated, map[string]any{"replace": "explicit", "new": true}; !equalAnyMap(got, want) {
		t.Fatalf("isolated MergeActionArguments() = %#v, want %#v", got, want)
	}
	rooted := MergeActionArguments("scalar", map[string]any{"__root__": "override"}, false)
	if rooted["__root__"] != "override" {
		t.Fatalf("scalar root overlay = %#v, want explicit __root__ override", rooted)
	}
}

func TestActionInputIsolatedTraversesWrappers(t *testing.T) {
	inner := action.New("test.input_isolation", func(_ context.Context, input any) (any, error) { return input, nil }).Build()
	isolated := inputIsolationTestWrapper{AnyAction: inner, isolate: true}
	outer := inputIsolationTestWrapper{AnyAction: isolated}
	if !ActionInputIsolated(outer) {
		t.Fatal("ActionInputIsolated() = false for an isolation marker behind wrappers")
	}
	if ActionInputIsolated(inner) {
		t.Fatal("ActionInputIsolated() = true for an action without an isolation marker")
	}
}

type inputIsolationTestWrapper struct {
	action.AnyAction
	isolate bool
}

func (w inputIsolationTestWrapper) IsolateActionInput() bool        { return w.isolate }
func (w inputIsolationTestWrapper) WrappedAction() action.AnyAction { return w.AnyAction }

func equalAnyMap(got, want map[string]any) bool {
	if len(got) != len(want) {
		return false
	}
	for key, value := range want {
		if got[key] != value {
			return false
		}
	}
	return true
}
