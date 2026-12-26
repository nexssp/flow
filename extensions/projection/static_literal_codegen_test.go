package projection

import (
	"testing"

	"github.com/nexssp/flow/compiler"
)

func TestStaticLiteralProjectionValueRecursesThroughObjectsAndArrays(t *testing.T) {
	t.Parallel()

	value, ok := StaticLiteralProjectionValue(`invoice_id: "INV-TEST", lines: [{ sku: "A-17", quantity: 2, active: true, note: null }]`, compiler.Position{File: "literal.nflow", Line: 3, Col: 1})
	if !ok || value.Kind != compiler.ValueMap || len(value.Map) != 2 {
		t.Fatalf("static projection value = %#v, found=%t; want a two-field object", value, ok)
	}
	lines := value.Map[1].Value
	if lines.Kind != compiler.ValueSlice || len(lines.Slice) != 1 {
		t.Fatalf("lines = %#v, want one-item array", lines)
	}
	line := lines.Slice[0]
	if line.Kind != compiler.ValueMap || len(line.Map) != 4 {
		t.Fatalf("line = %#v, want four-field object", line)
	}
	if got := line.Map[1].Value; got.Kind != compiler.ValueTyped || got.Typed != 2 {
		t.Fatalf("quantity = %#v, want an exact int literal", got)
	}
	if got := line.Map[2].Value; got.Kind != compiler.ValueBool || !got.Bool {
		t.Fatalf("active = %#v, want true", got)
	}
	if got := line.Map[3].Value; got.Kind != compiler.ValueNull {
		t.Fatalf("note = %#v, want null", got)
	}
}

func TestStaticLiteralProjectionValueRejectsDynamicContent(t *testing.T) {
	t.Parallel()

	for _, source := range []string{
		`value: input.value`,
		`nested: { value: .value }`,
		`value: 1 + 2`,
	} {
		t.Run(source, func(t *testing.T) {
			if value, ok := StaticLiteralProjectionValue(source, compiler.Position{}); ok {
				t.Fatalf("StaticLiteralProjectionValue(%q) = %#v, found=true; want rejection", source, value)
			}
		})
	}
}
