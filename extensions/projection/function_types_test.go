package projection

import (
	"reflect"
	"testing"
)

func TestFunctionTypeSupportsCollectionsAndWhitespace(t *testing.T) {
	t.Parallel()
	cases := map[string]reflect.Type{
		"[]int":                     reflect.TypeFor[[]int](),
		"[] string":                 reflect.TypeFor[[]string](),
		"map[string]any":            reflect.TypeFor[map[string]any](),
		"map[string] any":           reflect.TypeFor[map[string]any](),
		"[]map[string] any":         reflect.TypeFor[[]map[string]any](),
		"map[string][]float64":      reflect.TypeFor[map[string][]float64](),
		"map[string]map[string]int": reflect.TypeFor[map[string]map[string]int](),
	}
	for name, want := range cases {
		got, ok := ParseFunctionType(name)
		if !ok || got != want {
			t.Errorf("ParseFunctionType(%q) = %v, %v; want %v, true", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "[]", "map[string]", "map[int]string", "unknown"} {
		if got, ok := ParseFunctionType(name); ok {
			t.Errorf("ParseFunctionType(%q) = %v, true; want unsupported", name, got)
		}
	}
}

func TestResultTypeOptionRejectsUnknownTypeWithoutPanic(t *testing.T) {
	t.Parallel()
	if option := resultTypeOption("unknown"); option != nil {
		t.Fatal("resultTypeOption(unknown) returned an option, want nil")
	}
}

func TestCoerceFunctionValueUnwrapsInterfaceMapKeys(t *testing.T) {
	t.Parallel()
	input := map[any]any{
		"tag":   "audit",
		"count": float64(2),
		"items": []any{"one", "two"},
	}
	got, err := coerceFunctionValue(input, reflect.TypeFor[map[string]any]())
	if err != nil {
		t.Fatalf("coerce map[any]any to map[string]any: %v", err)
	}
	want := map[string]any{"tag": "audit", "count": float64(2), "items": []any{"one", "two"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("coerced map = %#v, want %#v", got, want)
	}

	converted, err := coerceFunctionValue(map[any]any{"tag": "audit"}, reflect.TypeFor[map[string]string]())
	if err != nil {
		t.Fatalf("coerce interface-keyed string map: %v", err)
	}
	if !reflect.DeepEqual(converted, map[string]string{"tag": "audit"}) {
		t.Fatalf("coerced string map = %#v, want map[string]string", converted)
	}

	if _, err := coerceFunctionValue(map[any]any{1: "audit"}, reflect.TypeFor[map[string]any]()); err == nil {
		t.Fatal("coerce integer map key to string unexpectedly succeeded")
	}
	if _, err := coerceFunctionValue(map[any]any{nil: "audit"}, reflect.TypeFor[map[string]any]()); err == nil {
		t.Fatal("coerce null map key to string unexpectedly succeeded")
	}
	if _, err := coerceFunctionValue([]any{"not-an-int"}, reflect.TypeFor[[]int]()); err == nil {
		t.Fatal("coerce invalid slice element unexpectedly succeeded")
	}
}
