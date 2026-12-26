package runner

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestGeneratedProjectionSliceUsesSourceBounds(t *testing.T) {
	values := []int{1, 2, 3, 4}
	tests := []struct {
		name    string
		from    any
		hasFrom bool
		to      any
		hasTo   bool
		want    []int
	}{
		{name: "omitted start", to: int64(2), hasTo: true, want: []int{1, 2}},
		{name: "omitted end", from: int64(2), hasFrom: true, want: []int{3, 4}},
		{name: "negative start", from: int64(-2), hasFrom: true, want: []int{3, 4}},
		{name: "negative end", to: int64(-1), hasTo: true, want: []int{1, 2, 3}},
		{name: "clamped and reversed", from: int64(20), hasFrom: true, to: int64(2), hasTo: true, want: []int{}},
		{name: "whole sequence", want: values},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual, err := GeneratedProjectionSlice(values, test.from, test.hasFrom, test.to, test.hasTo, false)
			if err != nil {
				t.Fatalf("GeneratedProjectionSlice: %v", err)
			}
			if !reflect.DeepEqual(actual, test.want) {
				t.Fatalf("slice = %#v, want %#v", actual, test.want)
			}
		})
	}
}

func TestGeneratedProjectionSliceSupportsStringsAndOptionalNil(t *testing.T) {
	actual, err := GeneratedProjectionSlice("projection", int64(4), true, nil, false, false)
	if err != nil {
		t.Fatalf("slice string: %v", err)
	}
	if actual != "ection" {
		t.Fatalf("string slice = %#v, want %q", actual, "ection")
	}
	actual, err = GeneratedProjectionSlice(nil, nil, false, nil, false, true)
	if err != nil || actual != nil {
		t.Fatalf("optional nil slice = %#v, %v; want nil, nil", actual, err)
	}
}

func TestGeneratedProjectionCallInvokesFunctionsAndMethods(t *testing.T) {
	called, err := GeneratedProjectionCall(func(value int64) (string, error) {
		return strings.Repeat("x", int(value)), nil
	}, []any{int64(3)})
	if err != nil {
		t.Fatalf("invoke dynamic function: %v", err)
	}
	if called != "xxx" {
		t.Fatalf("dynamic function result = %#v, want xxx", called)
	}

	var builder strings.Builder
	method, err := GeneratedProjectionMember(&builder, "WriteString", false)
	if err != nil {
		t.Fatalf("read method value: %v", err)
	}
	called, err = GeneratedProjectionCall(method, []any{"Flow"})
	if err != nil {
		t.Fatalf("invoke method value: %v", err)
	}
	if called != 4 || builder.String() != "Flow" {
		t.Fatalf("method result = %#v and builder = %q, want 4 and Flow", called, builder.String())
	}
}

func TestGeneratedProjectionNamedCallAndTypedCoercion(t *testing.T) {
	functions := map[string]GeneratedProjectionFunction{
		"example.last": func(_ map[string]any, arguments []any) (any, error) {
			values, ok := arguments[0].([]int64)
			if !ok {
				return nil, fmt.Errorf("got %T, want []int64", arguments[0])
			}
			return values[len(values)-1], nil
		},
	}
	environment := map[string]any{generatedProjectionFunctionsKey: functions}
	converted, err := GeneratedProjectionCoerceFunctionValue([]any{int64(2), int64(5)}, "[]int64")
	if err != nil {
		t.Fatalf("coerce typed slice: %v", err)
	}
	actual, err := GeneratedProjectionCallNamed(environment, "example.last", []any{converted})
	if err != nil {
		t.Fatalf("invoke named function: %v", err)
	}
	if actual != int64(5) {
		t.Fatalf("named function result = %#v, want int64(5)", actual)
	}
	if got := GeneratedProjectionFunctionEnvironment(environment)[generatedProjectionFunctionsKey]; got == nil {
		t.Fatal("function-local environment lost the named function table")
	}
}
