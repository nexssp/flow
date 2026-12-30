package compiler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
)

func TestUnresolvedCapabilityErrorCarriesNameAndClassification(t *testing.T) {
	resolver, err := NewDynamicResolver()
	if err != nil {
		t.Fatal(err)
	}
	atom := &Atom{
		Name: "distribute.map",
		Args: map[string]*Value{"action": {Kind: ValueBare, Str: "pipeline.local_support"}},
	}
	err = resolveArgSchema(resolver, atom, []ArgFieldSpec{{Name: "action", Kind: ArgCapabilityRef}})
	assertUnresolvedCapabilityError(t, err, "pipeline.local_support", xerr.KindValidation)
	if got := err.Error(); got != `[Validation] distribute.map.action: unknown capability "pipeline.local_support"` {
		t.Fatalf("ArgCapabilityRef diagnostic = %q", got)
	}

	_, err = (&Atom{Name: "pipeline.local_support"}).Build(context.Background(), &BuildContext{Resolver: resolver})
	assertUnresolvedCapabilityError(t, err, "pipeline.local_support", xerr.KindNotFound)
	if got := err.Error(); got != "[NotFound] capability pipeline.local_support not registered" {
		t.Fatalf("action diagnostic = %q", got)
	}
}

func assertUnresolvedCapabilityError(t *testing.T, err error, name string, kind xerr.Kind) {
	t.Helper()
	var unresolved *UnresolvedCapabilityError
	if !errors.As(err, &unresolved) {
		t.Fatalf("error %v does not expose an UnresolvedCapabilityError", err)
	}
	if got := unresolved.CapabilityName(); got != name {
		t.Fatalf("capability name = %q, want %q", got, name)
	}
	if got := xerr.KindFrom(err); got != kind {
		t.Fatalf("error kind = %q, want %q: %v", got, kind, err)
	}
}

func TestResolveArgSchemaChecksPrimitiveLiteralTypes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		kind      ArgKind
		value     *Value
		wantError string
	}{
		{name: "string literal", kind: ArgString, value: &Value{Kind: ValueString, Str: "ready"}},
		{name: "bare string", kind: ArgString, value: &Value{Kind: ValueBare, Str: "ready"}},
		{name: "string rejects number", kind: ArgString, value: &Value{Kind: ValueNumber, Num: 3}, wantError: "expected string, got number"},
		{name: "string rejects missing value", kind: ArgString, value: nil, wantError: "expected string, got missing value"},
		{name: "integer literal", kind: ArgInt, value: &Value{Kind: ValueNumber, Num: 3}},
		{name: "integer rejects fraction", kind: ArgInt, value: &Value{Kind: ValueNumber, Num: 3.5}, wantError: "expected integer, got non-integer number"},
		{name: "integer rejects signed overflow", kind: ArgInt, value: &Value{Kind: ValueNumber, Num: float64(1 << 63)}, wantError: "expected integer, got non-integer number"},
		{name: "integer rejects string", kind: ArgInt, value: &Value{Kind: ValueString, Str: "3"}, wantError: "expected integer, got string"},
		{name: "float literal", kind: ArgFloat, value: &Value{Kind: ValueNumber, Num: 3.5}},
		{name: "float accepts integer literal", kind: ArgFloat, value: &Value{Kind: ValueNumber, Num: 3}},
		{name: "float rejects string", kind: ArgFloat, value: &Value{Kind: ValueString, Str: "3.5"}, wantError: "expected float, got string"},
		{name: "float accepts typed float32", kind: ArgFloat, value: &Value{Kind: ValueTyped, Typed: float32(3.5)}},
		{name: "float rejects typed string", kind: ArgFloat, value: &Value{Kind: ValueTyped, Typed: "3.5"}, wantError: "expected float, got typed value"},
		{name: "boolean literal", kind: ArgBool, value: &Value{Kind: ValueBool, Bool: true}},
		{name: "boolean rejects string", kind: ArgBool, value: &Value{Kind: ValueString, Str: "true"}, wantError: "expected bool, got string"},
		{name: "dynamic reference deferred", kind: ArgInt, value: &Value{Kind: ValueRef, Ref: "amount"}},
		{name: "dynamic expression deferred", kind: ArgBool, value: &Value{Kind: ValueExpression, Expression: ".enabled"}},
		{name: "typed integer", kind: ArgInt, value: &Value{Kind: ValueTyped, Typed: int64(9)}},
		{name: "typed unsigned overflow", kind: ArgInt, value: &Value{Kind: ValueTyped, Typed: uint64(1 << 63)}, wantError: "expected integer, got typed value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := resolveArgSchema(nil, &Atom{
				Name: "test.action",
				Args: map[string]*Value{"value": tc.value},
			}, []ArgFieldSpec{{Name: "value", Kind: tc.kind}})
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("resolveArgSchema() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("resolveArgSchema() error = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestBundleArgumentSchemasRekeysAliasesAndRejectsCollisions(t *testing.T) {
	t.Parallel()
	first := Bundle{
		ID:    "first",
		Alias: "local",
		ArgSchemas: map[string][]ArgFieldSpec{
			"schema.wrap": {{Name: "action", Kind: ArgCapabilityRef}},
		},
	}
	schemas, err := BundleArgumentSchemas(first)
	if err != nil {
		t.Fatalf("BundleArgumentSchemas() error = %v", err)
	}
	if _, ok := schemas["local.wrap"]; !ok {
		t.Fatalf("schemas = %#v, want aliased key local.wrap", schemas)
	}
	if _, ok := schemas["schema.wrap"]; ok {
		t.Fatalf("schemas retained unaliased key: %#v", schemas)
	}

	second := Bundle{ID: "second", ArgSchemas: map[string][]ArgFieldSpec{
		"local.wrap": {{Name: "other", Kind: ArgString}},
	}}
	if _, err := BundleArgumentSchemas(first, second); err == nil || !strings.Contains(err.Error(), "duplicate argument schema") {
		t.Fatalf("BundleArgumentSchemas() error = %v, want duplicate schema error", err)
	}
}
