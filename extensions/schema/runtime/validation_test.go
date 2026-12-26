package runtime

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestApplyDefaultsAndValidateDurationField(t *testing.T) {
	t.Parallel()

	schema := Schema{
		Name: "Timer",
		Fields: []Field{{
			Name: "Timeout", JSONName: "timeout", Kind: KindDuration,
			HasDefault: true, Default: 5 * time.Second,
		}},
	}
	values, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate duration default: %v", err)
	}
	if got := values["timeout"]; got != 5*time.Second {
		t.Fatalf("duration default = %#v, want %s", got, 5*time.Second)
	}

	if _, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{"timeout": "5s"}); err == nil {
		t.Fatal("duration validator accepted a string without the Go-action input normalization boundary")
	}
	values, err = ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{"timeout": 7 * time.Second})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate typed duration: %v", err)
	}
	if got := values["timeout"]; got != 7*time.Second {
		t.Fatalf("typed duration = %#v, want %s", got, 7*time.Second)
	}
}

func TestApplyDefaultsAndValidateNestedSchemaSlice(t *testing.T) {
	t.Parallel()

	product := Schema{
		Name: "Product",
		Fields: []Field{{
			Name: "Name", JSONName: "name", Kind: KindString, Required: true,
			HasDefault: true, Default: "standard", Validate: "required",
		}},
	}
	line := Schema{
		Name: "InvoiceLine",
		Fields: []Field{
			{Name: "SKU", JSONName: "sku", Kind: KindString, Required: true, Validate: "required"},
			{Name: "Quantity", JSONName: "quantity", Kind: KindNumber, HasDefault: true, Default: int(1), Validate: "gt=0"},
			{Name: "Product", JSONName: "product", Kind: KindObject, Required: true, Nested: &product},
		},
	}
	invoice := Schema{
		Name: "Invoice",
		Fields: []Field{{
			Name: "Lines", JSONName: "lines", Kind: KindObject, Slice: true, Required: true,
			Validate: "min=1,dive,required", Nested: &line,
		}},
	}

	values, err := ApplyDefaultsAndValidate(context.Background(), invoice, map[string]any{
		"lines": []any{map[string]any{"sku": "SKU-1", "product": map[string]any{}}},
	})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate nested invoice: %v", err)
	}
	lines, ok := values["lines"].([]any)
	if !ok || len(lines) != 1 {
		t.Fatalf("normalized lines = %#v, want one map element", values["lines"])
	}
	lineValues, ok := lines[0].(map[string]any)
	if !ok {
		t.Fatalf("normalized line = %#v, want map[string]any", lines[0])
	}
	if got := lineValues["quantity"]; got != int(1) {
		t.Fatalf("nested quantity default = %#v, want 1", got)
	}
	productValues, ok := lineValues["product"].(map[string]any)
	if !ok || productValues["name"] != "standard" {
		t.Fatalf("direct nested product = %#v, want name default", lineValues["product"])
	}

	_, err = ApplyDefaultsAndValidate(context.Background(), invoice, map[string]any{
		"lines": []any{map[string]any{"product": map[string]any{}}},
	})
	if err == nil || !strings.Contains(err.Error(), "lines[0]") || !strings.Contains(err.Error(), "sku") {
		t.Fatalf("nested validation error = %v, want indexed line sku diagnostic", err)
	}
}
