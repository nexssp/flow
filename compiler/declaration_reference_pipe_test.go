package compiler

import (
	"context"
	"strings"
	"testing"

	kernelaction "github.com/nexssp/kernel/action"
)

type declarationReferenceContextExpr struct {
	protected Expr
	recovery  Expr
}

func (*declarationReferenceContextExpr) Node() {}

func (e *declarationReferenceContextExpr) Children() []Expr {
	return []Expr{e.protected, e.recovery}
}

func (*declarationReferenceContextExpr) Analyze(CapabilityResolver) error { return nil }

func (*declarationReferenceContextExpr) Build(context.Context, *BuildContext) (kernelaction.AnyAction, error) {
	return nil, nil
}

func (e *declarationReferenceContextExpr) DeclarationReferenceChildren(inputFields map[string]*Value) []DeclarationReferenceChild {
	return []DeclarationReferenceChild{
		{Expr: e.protected, InputFields: inputFields},
		{Expr: e.recovery},
	}
}

func TestValidateDeclarationReferencesUsesKnownPipedObjectFields(t *testing.T) {
	t.Parallel()

	schemas := map[string][]ArgFieldSpec{
		"test.action": {
			{Name: "schema", Kind: ArgString, DeclarationKind: "schema", Optional: true},
			{Name: "output_schema", Kind: ArgString, DeclarationKind: "schema", Optional: true},
		},
	}
	resolver := DeclarationResolver(func(_ map[string]any, name string) bool {
		return name == "Local" || name == "Included"
	})
	resolvers := map[string]DeclarationResolver{"schema": resolver}
	position := Position{File: "projection.nflow", Line: 3, Col: 12}
	field := func(kind ValueKind, str string) *Value {
		return &Value{Kind: kind, Str: str, Pos: position}
	}

	for _, tc := range []struct {
		name         string
		fields       map[string]*Value
		args         map[string]*Value
		params       map[string]string
		paramValues  map[string]any
		spreads      []*Value
		wantError    string
		wantPosition bool
	}{
		{
			name: "checks multiple declaration fields and ignores unrelated fields",
			fields: map[string]*Value{
				"schema":        field(ValueString, "Local"),
				"output_schema": field(ValueString, "Included"),
				"unrelated":     field(ValueNumber, ""),
			},
		},
		{
			name:      "unknown piped declaration",
			fields:    map[string]*Value{"schema": field(ValueString, "Missing")},
			wantError: `unknown schema "Missing"`, wantPosition: true,
		},
		{
			name:      "wrong-kind piped literal",
			fields:    map[string]*Value{"schema": field(ValueNumber, "")},
			wantError: "expected a schema declaration reference as a string, got number", wantPosition: true,
		},
		{
			name:   "missing field remains the action's responsibility",
			fields: map[string]*Value{"unrelated": field(ValueString, "Local")},
		},
		{
			name:   "dynamic projection value remains deferred",
			fields: map[string]*Value{},
		},
		{
			name:   "explicit argument overrides invalid piped value",
			fields: map[string]*Value{"schema": field(ValueString, "Missing")},
			args:   map[string]*Value{"schema": field(ValueString, "Local")},
		},
		{
			name:      "invalid explicit argument overrides valid piped value",
			fields:    map[string]*Value{"schema": field(ValueString, "Local")},
			args:      map[string]*Value{"schema": field(ValueString, "Missing")},
			wantError: `unknown schema "Missing"`, wantPosition: true,
		},
		{
			name:   "legacy parameter overrides piped value",
			fields: map[string]*Value{"schema": field(ValueString, "Missing")},
			params: map[string]string{"schema": "Local"},
		},
		{
			name:        "native parameter overrides piped value",
			fields:      map[string]*Value{"schema": field(ValueString, "Missing")},
			paramValues: map[string]any{"schema": "Local"},
		},
		{
			name:    "dynamic argument spread defers inherited value",
			fields:  map[string]*Value{"schema": field(ValueString, "Missing")},
			spreads: []*Value{{Kind: ValueRef, Ref: "overrides"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projection := &ProjectionExpr{StaticValues: tc.fields}
			action := &Atom{Name: "test.action", Args: tc.args, Params: tc.params, ParamValues: tc.paramValues, ArgSpreads: tc.spreads}
			pipeline := &PipeExpr{L: projection, R: action}
			err := validateDeclarationReferences(pipeline, schemas, resolvers, nil)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("validation error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("validation error = %v, want substring %q", err, tc.wantError)
			}
			if tc.wantPosition {
				got, ok := PositionOf(err)
				if !ok || got != position {
					t.Fatalf("error position = (%+v, %t), want %+v; error: %v", got, ok, position, err)
				}
			}
		})
	}
}

func TestValidateDeclarationReferencesUsesImmediatePipeOutput(t *testing.T) {
	t.Parallel()
	resolver := DeclarationResolver(func(_ map[string]any, name string) bool { return name == "Local" })
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema", Optional: true}},
	}
	resolvers := map[string]DeclarationResolver{"schema": resolver}
	projection := func(name string) *ProjectionExpr {
		return &ProjectionExpr{StaticValues: map[string]*Value{
			"schema": {Kind: ValueString, Str: name},
		}}
	}

	for _, tc := range []struct {
		name       string
		expression Expr
		wantError  string
	}{
		{
			name: "transform output hides earlier map fields",
			expression: &PipeExpr{
				L: &PipeExpr{L: projection("Missing"), R: &Atom{Name: "test.transform"}},
				R: &Atom{Name: "test.action"},
			},
		},
		{
			name: "later projection replaces earlier map fields",
			expression: &PipeExpr{
				L: &PipeExpr{L: projection("Missing"), R: projection("Local")},
				R: &Atom{Name: "test.action"},
			},
		},
		{
			name: "immediate unknown projection is checked",
			expression: &PipeExpr{
				L: &PipeExpr{L: projection("Local"), R: projection("Missing")},
				R: &Atom{Name: "test.action"},
			},
			wantError: `unknown schema "Missing"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDeclarationReferences(tc.expression, schemas, resolvers, nil)
			if tc.wantError == "" && err != nil {
				t.Fatalf("validation error = %v, want nil", err)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("validation error = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestValidateDeclarationReferencesKeepsControlFlowValuesConservative(t *testing.T) {
	t.Parallel()
	resolver := DeclarationResolver(func(_ map[string]any, name string) bool { return name == "Local" })
	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema", Optional: true}},
	}
	resolvers := map[string]DeclarationResolver{"schema": resolver}
	projection := func(name string) *ProjectionExpr {
		return &ProjectionExpr{StaticValues: map[string]*Value{
			"schema": {Kind: ValueString, Str: name},
		}}
	}
	action := func() *Atom { return &Atom{Name: "test.action"} }

	for _, tc := range []struct {
		name       string
		expression Expr
		wantError  string
	}{
		{
			name: "same fallback outputs retain known field",
			expression: &PipeExpr{
				L: &FallbackExpr{L: projection("Missing"), R: projection("Missing")},
				R: action(),
			},
			wantError: `unknown schema "Missing"`,
		},
		{
			name: "fallback retains a common wrong literal kind",
			expression: &PipeExpr{
				L: &FallbackExpr{
					L: &ProjectionExpr{StaticValues: map[string]*Value{"schema": {Kind: ValueNumber, Num: 1}}},
					R: &ProjectionExpr{StaticValues: map[string]*Value{"schema": {Kind: ValueNumber, Num: 2}}},
				},
				R: action(),
			},
			wantError: "expected a schema declaration reference as a string, got number",
		},
		{
			name: "different fallback outputs are not guessed",
			expression: &PipeExpr{
				L: &FallbackExpr{L: projection("Missing"), R: projection("Local")},
				R: action(),
			},
		},
		{
			name: "conditional joins only identical then and else fields",
			expression: &PipeExpr{
				L: &ConditionalExpr{Cond: &LiteralExpr{Val: true}, Then: projection("Missing"), Else: projection("Missing")},
				R: action(),
			},
			wantError: `unknown schema "Missing"`,
		},
		{
			name: "parallel branch output does not leak downstream",
			expression: &PipeExpr{
				L: &ParallelExpr{Branches: []Expr{
					&PipeExpr{L: projection("Local"), R: &Atom{Name: "test.transform"}},
					&PipeExpr{L: projection("Missing"), R: &Atom{Name: "test.transform"}},
				}},
				R: action(),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDeclarationReferences(tc.expression, schemas, resolvers, nil)
			if tc.wantError == "" && err != nil {
				t.Fatalf("validation error = %v, want nil", err)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("validation error = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestValidateDeclarationReferencesRespectsChildInputBoundaries(t *testing.T) {
	t.Parallel()

	schemas := map[string][]ArgFieldSpec{
		"test.action": {{Name: "schema", Kind: ArgString, DeclarationKind: "schema", Optional: true}},
	}
	resolvers := map[string]DeclarationResolver{
		"schema": func(_ map[string]any, name string) bool { return name == "Local" },
	}
	input := &ProjectionExpr{StaticValues: map[string]*Value{
		"schema": {Kind: ValueString, Str: "Missing"},
	}}
	for _, tc := range []struct {
		name      string
		protected Expr
		recovery  Expr
		wantError string
	}{
		{
			name:      "recovery handler does not inherit protected input fields",
			protected: &Atom{Name: "test.transform"},
			recovery:  &Atom{Name: "test.action"},
		},
		{
			name:      "protected expression still inherits pipeline input fields",
			protected: &Atom{Name: "test.action"},
			recovery:  &Atom{Name: "test.transform"},
			wantError: `unknown schema "Missing"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expression := &PipeExpr{
				L: input,
				R: &declarationReferenceContextExpr{protected: tc.protected, recovery: tc.recovery},
			}
			err := validateDeclarationReferences(expression, schemas, resolvers, nil)
			if tc.wantError == "" && err != nil {
				t.Fatalf("validation error = %v, want nil", err)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("validation error = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}
