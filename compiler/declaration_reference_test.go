package compiler

import (
	"context"
	"strings"
	"testing"
)

func TestValidateDeclarationReferences(t *testing.T) {
	t.Parallel()

	resolver := DeclarationResolver(func(_ map[string]any, name string) bool {
		return name == "Local" || name == "library.Included"
	})
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema"}},
	}

	for _, tc := range []struct {
		name         string
		value        string
		wantError    string
		wantKind     ValueKind
		wantExpr     string
		wantPosition bool
	}{
		{name: "quoted local declaration", value: `"Local"`, wantKind: ValueString},
		{name: "bare aliased declaration", value: "library.Included", wantKind: ValueString},
		{name: "dynamic state reference", value: ".schema_name", wantKind: ValueRef},
		{name: "dynamic input path", value: "input.schema_name", wantKind: ValueExpression, wantExpr: "input.schema_name"},
		{name: "dynamic expression", value: `input.schema_name + "Suffix"`, wantKind: ValueExpression, wantExpr: `input.schema_name + "Suffix"`},
		{name: "unknown string declaration", value: `"Missing"`, wantError: `unknown schema "Missing"`, wantPosition: true},
		{name: "unknown bare declaration", value: "Missing", wantError: `unknown schema "Missing"`, wantPosition: true},
		{name: "wrong kind literal", value: "42", wantError: "expected a schema declaration reference as a string, got number", wantPosition: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := "test.action(\n  schema: " + tc.value + "\n)"
			ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil, source, "reference.nflow", 0).Parse()
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			err = validateDeclarationReferences(ast, schemas, map[string]DeclarationResolver{"schema": resolver}, nil)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("validation error = %v, want substring %q", err, tc.wantError)
				}
				if tc.wantPosition {
					position, ok := PositionOf(err)
					if !ok || position.File != "reference.nflow" || position.Line != 2 || position.Col != 11 {
						t.Fatalf("error position = (%+v, %t), want reference.nflow:2:11; error: %v", position, ok, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("validation: %v", err)
			}
			atom, ok := ast.(*Atom)
			if !ok {
				t.Fatalf("parsed expression has type %T, want *Atom", ast)
			}
			value := atom.Args["schema"]
			if value.Kind != tc.wantKind {
				t.Fatalf("validated value kind = %v, want %v", value.Kind, tc.wantKind)
			}
			if value.Expression != tc.wantExpr {
				t.Fatalf("validated expression = %q, want %q", value.Expression, tc.wantExpr)
			}
		})
	}
}

func TestValidateDeclarationReferencesRecognizesScopedDynamicValues(t *testing.T) {
	t.Parallel()
	resolver := DeclarationResolver(func(_ map[string]any, name string) bool { return name == "Local" || name == "Output" })
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema"}},
	}
	for _, tc := range []struct {
		name            string
		source          string
		initialBindings map[string]TypeDescriptor
		expression      string
	}{
		{
			name:            "typed input field",
			source:          "test.action(schema: req.schema_name)",
			initialBindings: map[string]TypeDescriptor{"req": {}},
			expression:      "req.schema_name",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil, tc.source, "dynamic.nflow", 0).Parse()
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if err := validateDeclarationReferencesWithBindings(ast, schemas, map[string]DeclarationResolver{"schema": resolver}, nil, tc.initialBindings); err != nil {
				t.Fatalf("validate dynamic declaration expression: %v", err)
			}
			var atom *Atom
			walkExpr(ast, func(node Expr) {
				if candidate, ok := node.(*Atom); ok && candidate.Name == "test.action" {
					atom = candidate
				}
			})
			if atom == nil {
				t.Fatal("parsed AST has no test.action atom")
			}
			value := atom.Args["schema"]
			if value.Kind != ValueExpression || value.Expression != tc.expression {
				t.Fatalf("validated value = (%v, %q), want dynamic expression %q", value.Kind, value.Expression, tc.expression)
			}
		})
	}

	asAST := &PipeExpr{
		L: &BindingExpr{Inner: &LiteralExpr{Val: "Output"}, Name: "target_schema"},
		R: &Atom{Name: "test.action", Args: map[string]*Value{
			"schema": {Kind: ValueBare, Str: "target_schema"},
		}},
	}
	if err := validateDeclarationReferencesWithBindings(asAST, schemas, map[string]DeclarationResolver{"schema": resolver}, nil, nil); err != nil {
		t.Fatalf("validate value from as binding: %v", err)
	}
	asAtom, ok := asAST.R.(*Atom)
	if !ok {
		t.Fatalf("as-bound AST right side has type %T, want *Atom", asAST.R)
	}
	if value := asAtom.Args["schema"]; value.Kind != ValueExpression || value.Expression != "target_schema" {
		t.Fatalf("as-bound declaration value = (%v, %q), want dynamic expression target_schema", value.Kind, value.Expression)
	}

	meta := map[string]any{
		"symbols": map[string]SymbolNamespace{
			"cfg": {Name: "cfg", Symbols: map[string]any{"out": "Output"}},
		},
	}
	ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil,
		"test.action(schema: cfg.out)", "symbol.nflow", 0).Parse()
	if err != nil {
		t.Fatalf("parse symbol reference: %v", err)
	}
	if err := validateDeclarationReferences(ast, schemas, map[string]DeclarationResolver{"schema": resolver}, meta); err != nil {
		t.Fatalf("validate declaration resolved from @symbols: %v", err)
	}
	atom, ok := ast.(*Atom)
	if !ok {
		t.Fatalf("symbol AST has type %T, want *Atom", ast)
	}
	if value := atom.Args["schema"]; value.Kind != ValueString || value.Str != "Output" {
		t.Fatalf("symbol declaration value = (%v, %q), want static string Output", value.Kind, value.Str)
	}
}

func TestValidateDeclarationReferencesLeavesMissingFieldChecksToAction(t *testing.T) {
	t.Parallel()
	ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil,
		"test.action()", "missing-field.nflow", 0).Parse()
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, optional := range []bool{true, false} {
		schemas := map[string][]ArgFieldSpec{
			"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema", Optional: optional}},
		}
		if err := validateDeclarationReferences(ast, schemas, map[string]DeclarationResolver{"schema": func(map[string]any, string) bool { return false }}, nil); err != nil {
			t.Fatalf("missing declaration field (optional=%t): %v", optional, err)
		}
	}
}

func TestValidateDeclarationReferencesDefersArgumentSpreads(t *testing.T) {
	t.Parallel()
	ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil,
		"test.action(\n  ... .overrides\n)", "spread.nflow", 0).Parse()
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema"}},
	}
	resolvers := map[string]DeclarationResolver{"schema": func(map[string]any, string) bool { return false }}
	if err := validateDeclarationReferences(ast, schemas, resolvers, nil); err != nil {
		t.Fatalf("spread-only declaration reference should remain runtime-checked: %v", err)
	}
}

func TestValidateDeclarationReferencesRequiresResolver(t *testing.T) {
	t.Parallel()
	ast, err := NewParserWithFileOffset(context.Background(), NewOperatorTable(), nil,
		"test.action(\n  schema: \"Local\"\n)", "missing-resolver.nflow", 0).Parse()
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema"}},
	}
	err = validateDeclarationReferences(ast, schemas, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `no resolver registered for declaration kind "schema"`) {
		t.Fatalf("validation error = %v, want missing-resolver diagnostic", err)
	}
	position, ok := PositionOf(err)
	if !ok || position.File != "missing-resolver.nflow" || position.Line != 2 || position.Col != 11 {
		t.Fatalf("error position = (%+v, %t), want missing-resolver.nflow:2:11; error: %v", position, ok, err)
	}
}

func TestBundleConfigChecksDeclarationResolverCoverageAndKeepsAliasesSeparate(t *testing.T) {
	t.Parallel()
	consumer := Bundle{
		ID:    "consumer",
		Alias: "agent",
		ArgSchemas: map[string][]ArgFieldSpec{
			"consumer.prompt": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema"}},
		},
	}
	if _, err := BundleConfigChecked(consumer); err == nil || !strings.Contains(err.Error(), `agent.prompt.schema references declaration kind "schema" without a registered resolver`) {
		t.Fatalf("BundleConfigChecked() error = %v, want missing declaration resolver", err)
	}

	owner := Bundle{
		ID: "schema-owner",
		DeclarationResolvers: map[string]DeclarationResolver{
			"schema": func(_ map[string]any, name string) bool { return name == "Local" },
		},
	}
	options, err := BundleConfigChecked(consumer, owner)
	if err != nil {
		t.Fatalf("BundleConfigChecked() with owner: %v", err)
	}
	config := applyCompileOptions(options)
	if _, ok := config.argSchemas["agent.prompt"]; !ok {
		t.Fatalf("mounted argument schemas = %#v, want aliased action key agent.prompt", config.argSchemas)
	}
	if config.declarationResolvers["schema"] == nil {
		t.Fatalf("mounted declaration resolvers = %#v, want stable schema kind", config.declarationResolvers)
	}
}

func TestBundleConfigRejectsInvalidDeclarationResolverContracts(t *testing.T) {
	t.Parallel()
	validResolver := DeclarationResolver(func(map[string]any, string) bool { return true })
	for _, tc := range []struct {
		name    string
		bundles []Bundle
		want    string
	}{
		{
			name:    "empty resolver kind",
			bundles: []Bundle{{ID: "owner", DeclarationResolvers: map[string]DeclarationResolver{"": validResolver}}},
			want:    "invalid kind",
		},
		{
			name:    "whitespace resolver kind",
			bundles: []Bundle{{ID: "owner", DeclarationResolvers: map[string]DeclarationResolver{" schema ": validResolver}}},
			want:    "invalid kind",
		},
		{
			name:    "nil resolver",
			bundles: []Bundle{{ID: "owner", DeclarationResolvers: map[string]DeclarationResolver{"schema": nil}}},
			want:    "resolver for kind \"schema\" is nil",
		},
		{
			name: "duplicate resolver kind",
			bundles: []Bundle{
				{ID: "owner-one", DeclarationResolvers: map[string]DeclarationResolver{"schema": validResolver}},
				{ID: "owner-two", DeclarationResolvers: map[string]DeclarationResolver{"schema": validResolver}},
			},
			want: "duplicate declaration resolver for kind \"schema\"",
		},
		{
			name: "declaration field must be ArgString",
			bundles: []Bundle{
				{
					ID: "consumer",
					ArgSchemas: map[string][]ArgFieldSpec{
						"consumer.prompt": {{Name: "schema", Kind: ArgAny, DeclarationKind: "schema"}},
					},
				},
				{ID: "owner", DeclarationResolvers: map[string]DeclarationResolver{"schema": validResolver}},
			},
			want: "declaration references must use ArgString",
		},
		{
			name: "whitespace declaration kind",
			bundles: []Bundle{
				{
					ID: "consumer",
					ArgSchemas: map[string][]ArgFieldSpec{
						"consumer.prompt": {{Name: "schema", Kind: ArgString, DeclarationKind: " schema "}},
					},
				},
				{ID: "owner", DeclarationResolvers: map[string]DeclarationResolver{"schema": validResolver}},
			},
			want: "invalid declaration kind",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := BundleConfigChecked(tc.bundles...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("BundleConfigChecked() error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
