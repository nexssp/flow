package runner

import (
	"reflect"
	"strings"
	"testing"
)

func TestGeneratedProjectionBinaryMatchesExprOperatorSemantics(t *testing.T) {
	t.Parallel()

	const large = int64(9_007_199_254_740_993)
	tests := []struct {
		name     string
		operator string
		left     any
		right    any
		want     any
	}{
		{name: "integer division is floating point", operator: "/", left: 7, right: 2, want: 3.5},
		{name: "large integer addition stays exact", operator: "+", left: large, right: int64(1), want: int64(9_007_199_254_740_994)},
		{name: "large integer equality stays exact", operator: "==", left: large, right: int64(9_007_199_254_740_992), want: false},
		{name: "membership supports maps", operator: "in", left: "key", right: map[string]int{"key": 1}, want: true},
		{name: "contains", operator: "contains", left: "nflow", right: "flo", want: true},
		{name: "startsWith", operator: "startsWith", left: "nflow", right: "n", want: true},
		{name: "endsWith", operator: "endsWith", left: "nflow", right: "w", want: true},
		{name: "matches", operator: "matches", left: "nflow", right: "^nf", want: true},
		{name: "exponent", operator: "**", left: 2, right: 3, want: float64(8)},
		{name: "range", operator: "..", left: 2, right: 4, want: []int{2, 3, 4}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := GeneratedProjectionBinary(test.operator, test.left, test.right)
			if err != nil {
				t.Fatalf("GeneratedProjectionBinary(%q): %v", test.operator, err)
			}
			if !generatedProjectionTestEqual(got, test.want) {
				t.Fatalf("GeneratedProjectionBinary(%q, %#v, %#v) = (%T) %#v, want (%T) %#v", test.operator, test.left, test.right, got, got, test.want, test.want)
			}
		})
	}
}

func TestGeneratedProjectionStringOperatorsRejectInvalidTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		operator string
		left     any
		right    any
		wantErr  string
	}{
		{name: "contains left operand", operator: "contains", left: 7, right: "seven", wantErr: "string left operand"},
		{name: "contains right operand", operator: "contains", left: "seven", right: 7, wantErr: "string right operand"},
		{name: "matches pattern", operator: "matches", left: "seven", right: 7, wantErr: "string pattern"},
		{name: "matches value", operator: "matches", left: 7, right: "seven", wantErr: "matches is not defined"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := GeneratedProjectionBinary(test.operator, test.left, test.right)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("GeneratedProjectionBinary(%q, %#v, %#v) error = %v, want substring %q", test.operator, test.left, test.right, err, test.wantErr)
			}
		})
	}
}

func TestGeneratedProjectionSumAndUnaryPreserveLargeIntegers(t *testing.T) {
	t.Parallel()

	const large = int64(9_007_199_254_740_993)
	sum, err := GeneratedProjectionSum([]int64{large, 1})
	if err != nil {
		t.Fatalf("GeneratedProjectionSum: %v", err)
	}
	if want := int64(9_007_199_254_740_994); !generatedProjectionTestEqual(sum, want) {
		t.Fatalf("sum = (%T) %v, want (%T) %v", sum, sum, want, want)
	}
	negative, err := GeneratedProjectionUnary("-", large)
	if err != nil {
		t.Fatalf("GeneratedProjectionUnary: %v", err)
	}
	if want := -large; !generatedProjectionTestEqual(negative, want) {
		t.Fatalf("negative = (%T) %v, want (%T) %v", negative, negative, want, want)
	}
}

func TestGeneratedProjectionLetSurvivesChildPayloadNameCollision(t *testing.T) {
	t.Parallel()

	parent := map[string]any{
		"__root__":                     map[string]any{"total": 100},
		"__state__":                    map[string]any{"total": 100},
		"total":                        100,
		"__projection_lexical_names__": map[string]struct{}{},
	}
	parent = GeneratedProjectionBind(parent, "total", 12)
	child := GeneratedProjectionChildEnvironment(parent, map[string]any{"total": 1}, 0)
	if got := child["total"]; got != 12 {
		t.Fatalf("child total = %#v, want outer lexical binding 12", got)
	}
	if _, tracked := child["__projection_lexical_names__"].(map[string]struct{})["total"]; !tracked {
		t.Fatal("local let name was not retained in the child environment")
	}
}

func TestGeneratedProjectionAcronymAliases(t *testing.T) {
	t.Parallel()

	type record struct {
		OrderID    string
		SKU        string
		HTTPServer string
	}
	input := record{OrderID: "order-1", SKU: "sku-1", HTTPServer: "server"}
	environment := GeneratedProjectionEnvironment(t.Context(), input)
	for name, want := range map[string]string{
		"order_id":    "order-1",
		"sku":         "sku-1",
		"http_server": "server",
	} {
		if got := environment[name]; got != want {
			t.Errorf("environment[%q] = %#v, want %q", name, got, want)
		}
		got, err := GeneratedProjectionMember(input, name, false)
		if err != nil {
			t.Errorf("GeneratedProjectionMember(%q): %v", name, err)
		} else if got != want {
			t.Errorf("GeneratedProjectionMember(%q) = %#v, want %q", name, got, want)
		}
	}
}

func TestGeneratedProjectionIntegerCoercionKeepsExactInt64Range(t *testing.T) {
	t.Parallel()

	for _, value := range []int64{9_007_199_254_740_993, 1<<63 - 1} {
		got, err := GeneratedProjectionCoerceFunctionValue(value, "int64")
		if err != nil {
			t.Errorf("coerce %d to int64: %v", value, err)
			continue
		}
		if got != value {
			t.Errorf("coerce %d to int64 = (%T) %v", value, got, got)
		}
	}
}

func generatedProjectionTestEqual(left, right any) bool {
	if reflect.DeepEqual(left, right) {
		return true
	}
	leftValue, rightValue := reflect.ValueOf(left), reflect.ValueOf(right)
	if !leftValue.IsValid() || !rightValue.IsValid() {
		return false
	}
	signedInteger := func(kind reflect.Kind) bool {
		return kind >= reflect.Int && kind <= reflect.Int64
	}
	if signedInteger(leftValue.Kind()) && signedInteger(rightValue.Kind()) {
		return leftValue.Int() == rightValue.Int()
	}
	return false
}
