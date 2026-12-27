package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nexssp/flow/compiler/secret"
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

func TestValidateWithoutDefaultsDoesNotApplyDefaults(t *testing.T) {
	t.Parallel()

	product := Schema{
		Name: "Product",
		Fields: []Field{{
			Name: "Name", JSONName: "name", Kind: KindString, Required: true,
			HasDefault: true, Default: "standard", Validate: "required",
		}},
	}
	invoice := Schema{
		Name: "Invoice",
		Fields: []Field{{
			Name: "Lines", JSONName: "lines", Kind: KindObject, Slice: true, Nested: &product,
		}},
	}
	if err := ValidateWithoutDefaults(context.Background(), invoice, map[string]any{
		"lines": []any{map[string]any{"name": "explicit"}},
	}); err != nil {
		t.Fatalf("ValidateWithoutDefaults with explicit values: %v", err)
	}
	payload := map[string]any{"lines": []any{map[string]any{}}}
	err := ValidateWithoutDefaults(context.Background(), invoice, payload)
	if err == nil || !strings.Contains(err.Error(), "lines[0]") || !strings.Contains(err.Error(), "name") {
		t.Fatalf("ValidateWithoutDefaults error = %v, want nested required name error without a default", err)
	}
	line, ok := payload["lines"].([]any)[0].(map[string]any)
	if !ok {
		t.Fatalf("payload line = %#v, want map", payload["lines"])
	}
	if _, exists := line["name"]; exists {
		t.Fatalf("ValidateWithoutDefaults mutated missing field into %#v", line["name"])
	}

	input := Schema{
		Name: "Input",
		Fields: []Field{{
			Name: "Name", JSONName: "name", Kind: KindString, HasDefault: true, Default: "guest",
		}},
	}
	object := map[string]any{}
	if err := ValidateWithoutDefaults(context.Background(), input, object); err != nil {
		t.Fatalf("ValidateWithoutDefaults top level: %v", err)
	}
	if _, exists := object["name"]; exists {
		t.Fatalf("ValidateWithoutDefaults applied default %#v", object["name"])
	}
}

func TestFriendlyTypeNamesDuration(t *testing.T) {
	t.Parallel()
	if got := FriendlyType(5 * time.Second); got != "duration" {
		t.Fatalf("FriendlyType(time.Duration) = %q, want duration", got)
	}
}

func TestApplyDefaultsAndValidateMapPointerEnumAndSecret(t *testing.T) {
	t.Parallel()

	schema := Schema{
		Name: "Fields",
		Fields: []Field{
			{Name: "Labels", JSONName: "labels", Kind: KindObject, Map: true, HasDefault: true, Default: map[string]any{"team": "default"}},
			{Name: "Optional", JSONName: "optional", Kind: KindString, Pointer: true},
			{Name: "State", JSONName: "state", Kind: KindString, EnumValues: []string{"pending", "settled"}, HasDefault: true, Default: "pending"},
			{Name: "States", JSONName: "states", Kind: KindString, Slice: true, EnumValues: []string{"pending", "settled"}},
			{Name: "Token", JSONName: "token", Kind: KindSecret, Required: true},
		},
	}
	values, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{
		"optional": nil,
		"states":   []any{"settled", "pending"},
		"token":    "s3cr3t",
	})
	if err != nil {
		t.Fatalf("ApplyDefaultsAndValidate map/pointer/enum/secret: %v", err)
	}
	labels, ok := values["labels"].(map[string]any)
	if !ok || labels["team"] != "default" {
		t.Fatalf("labels default = %#v, want team=default", values["labels"])
	}
	if values["optional"] != nil {
		t.Fatalf("optional pointer = %#v, want nil", values["optional"])
	}
	if values["state"] != "pending" {
		t.Fatalf("state default = %#v, want pending", values["state"])
	}
	token, ok := values["token"].(secret.Value)
	if !ok {
		t.Fatalf("token = %T, want secret.Value", values["token"])
	}
	if err := secret.WithValue(token, func(value []byte) error {
		if string(value) != "s3cr3t" {
			t.Errorf("token = %q, want s3cr3t", string(value))
		}
		return nil
	}); err != nil {
		t.Fatalf("secret.WithValue: %v", err)
	}
}

func TestCheckFieldKindMapPointerAndEnumDiagnostics(t *testing.T) {
	t.Parallel()

	if detail, bad := CheckFieldKind(Field{JSONName: "optional", Kind: KindString, Pointer: true}, nil); bad {
		t.Fatalf("nil pointer rejected: %#v", detail)
	}
	if detail, bad := CheckFieldKind(Field{JSONName: "labels", Kind: KindObject, Map: true}, "not-an-object"); !bad || detail.Validation != "map" || detail.Value != "must be an object (got string)" {
		t.Fatalf("map diagnostic = %#v, bad=%t", detail, bad)
	}
	if detail, bad := CheckFieldKind(Field{JSONName: "token", Kind: KindSecret}, "plain"); !bad || detail.Validation != "secret" || detail.Value != "must be a secret value (got string)" {
		t.Fatalf("secret diagnostic = %#v, bad=%t", detail, bad)
	}

	schema := Schema{Name: "Enum", Fields: []Field{{
		Name: "State", JSONName: "state", Kind: KindString, EnumValues: []string{"pending", "settled"},
	}}}
	_, err := ApplyDefaultsAndValidate(context.Background(), schema, map[string]any{"state": "unknown"})
	if err == nil || !strings.Contains(err.Error(), `field "state" must be one of [pending settled] (got "unknown")`) {
		t.Fatalf("enum diagnostic = %v", err)
	}
	sliceSchema := Schema{Name: "EnumSlice", Fields: []Field{{
		Name: "States", JSONName: "states", Kind: KindString, Slice: true, EnumValues: []string{"pending", "settled"},
	}}}
	_, err = ApplyDefaultsAndValidate(context.Background(), sliceSchema, map[string]any{"states": []any{"pending", "unknown"}})
	if err == nil || !strings.Contains(err.Error(), `field "states" element 1 must be one of [pending settled] (got "unknown")`) {
		t.Fatalf("slice enum diagnostic = %v", err)
	}
}
