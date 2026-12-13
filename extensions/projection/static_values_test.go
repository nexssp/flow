package projection

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	matchExtension "github.com/nexssp/flow/extensions/match"
	"github.com/nexssp/flow/extensions/syntax"
)

func TestProjectionStaticObjectValues(t *testing.T) {
	t.Parallel()
	parsed, err := newProjectionParser(t, `{ schema: "Local", output_schema: "Included", count: 42, enabled: true }`).Parse()
	if err != nil {
		t.Fatalf("parse projection: %v", err)
	}
	projection, ok := parsed.(*compiler.ProjectionExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.ProjectionExpr", parsed)
	}
	values := projection.StaticObjectValues()
	for key, want := range map[string]struct {
		kind compiler.ValueKind
		str  string
	}{
		"schema":        {kind: compiler.ValueString, str: "Local"},
		"output_schema": {kind: compiler.ValueString, str: "Included"},
		"count":         {kind: compiler.ValueNumber},
		"enabled":       {kind: compiler.ValueBool},
	} {
		got := values[key]
		if got == nil || got.Kind != want.kind || got.Str != want.str {
			t.Errorf("static value %q = %#v, want kind %v and string %q", key, got, want.kind, want.str)
		}
	}
}

func TestProjectionStaticObjectValuesDeferDynamicFields(t *testing.T) {
	t.Parallel()
	parsed, err := newProjectionParser(t, `{ schema: input.schema, unrelated: .value + "suffix" }`).Parse()
	if err != nil {
		t.Fatalf("parse projection: %v", err)
	}
	projection, ok := parsed.(*compiler.ProjectionExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.ProjectionExpr", parsed)
	}
	if values := projection.StaticObjectValues(); len(values) != 0 {
		t.Fatalf("static values = %#v, want no dynamically computed fields", values)
	}
	parsedBare, err := newProjectionParser(t, `{ schema: Local }`).Parse()
	if err != nil {
		t.Fatalf("parse bare projection value: %v", err)
	}
	bareProjection, ok := parsedBare.(*compiler.ProjectionExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.ProjectionExpr", parsedBare)
	}
	if values := bareProjection.StaticObjectValues(); len(values) != 0 {
		t.Fatalf("bare identifier values = %#v, want runtime resolution to remain authoritative", values)
	}
}

func TestProjectionStaticObjectValuesUseCurrentRawSource(t *testing.T) {
	t.Parallel()
	parsed, err := newProjectionParser(t, `{ schema: "Local" }`).Parse()
	if err != nil {
		t.Fatalf("parse projection: %v", err)
	}
	projection, ok := parsed.(*compiler.ProjectionExpr)
	if !ok {
		t.Fatalf("parsed expression type = %T, want *compiler.ProjectionExpr", parsed)
	}
	projection.Raw = `schema: "Rewritten"`
	if got := projection.StaticObjectValues()["schema"]; got == nil || got.Str != "Rewritten" {
		t.Fatalf("rewritten static value = %#v, want Rewritten", got)
	}
}

func TestCompilePipedProjectionDeclarationReference(t *testing.T) {
	t.Parallel()
	actionHandler := action.New("test.action", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Build()
	transformHandler := action.New("test.transform", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Build()
	resolver, err := compiler.NewDynamicResolver(
		Library(NewExprEvaluator()),
		action.Library{Name: "test", Actions: []action.AnyAction{actionHandler, transformHandler}},
	)
	if err != nil {
		t.Fatalf("create action resolver: %v", err)
	}
	standardSyntax := syntax.Bundle(nil)
	primaries := append([]compiler.PrimaryExtension(nil), standardSyntax.Primaries...)
	primaries = append(primaries, matchExtension.Bundle(nil).Primaries...)
	primaries = append(primaries, Extension{})
	compile := compiler.CompileAction(
		resolver,
		compiler.NewDirectiveTable(),
		compiler.NewModifierTable(),
		compiler.NewOperatorTable(standardSyntax.Operators...),
		compiler.NewPrimaryExtensionTable(primaries...),
		compiler.WithArgSchemas(map[string][]compiler.ArgFieldSpec{
			"test.action": {{Name: "schema", Kind: compiler.ArgString, DeclarationKind: "schema", Optional: true}},
		}),
		compiler.WithDeclarationResolvers(map[string]compiler.DeclarationResolver{
			"schema": func(_ map[string]any, name string) bool { return name == "Local" },
		}),
	)

	for _, tc := range []struct {
		name       string
		source     string
		wantError  string
		wantLine   int
		wantColumn int
	}{
		{name: "valid literal map field", source: `{ schema: "Local", prompt: "hello" } -> test.action`},
		{name: "unknown literal map field", source: `{ schema: "Missing" } -> test.action`, wantError: `unknown schema "Missing"`, wantLine: 1, wantColumn: 11},
		{name: "multiline unknown literal map field", source: "{\n  schema: \"Missing\"\n} -> test.action", wantError: `unknown schema "Missing"`, wantLine: 2, wantColumn: 11},
		{name: "unknown literal after inline if keeps source column", source: `{ active: if (true) { "yes" } else { "no" }, schema: "Missing" } -> test.action`, wantError: `unknown schema "Missing"`, wantLine: 1, wantColumn: 54},
		{name: "unknown literal after inline match keeps source column", source: `{ active: match("ok") { "ok" -> "yes", _ -> "no" }, schema: "Missing" } -> test.action`, wantError: `unknown schema "Missing"`, wantLine: 1, wantColumn: 61},
		{name: "wrong-kind literal map field", source: `{ schema: 42 } -> test.action`, wantError: "expected a schema declaration reference as a string, got number", wantLine: 1, wantColumn: 11},
		{name: "dynamic map field", source: `{ schema: input.schema } -> test.action`},
		{name: "explicit named argument overrides piped field", source: `{ schema: "Missing" } -> test.action(schema: "Local")`},
		{name: "dynamic spread defers piped field", source: `{ schema: "Missing" } -> test.action(...input.overrides)`},
		{name: "dynamic projection spread defers piped field", source: `{ schema: "Missing", ...input.overrides } -> test.action`},
		{name: "immediate nested pipe output", source: `{ schema: "Missing" } -> test.transform -> { schema: "Local" } -> test.action`},
		{name: "intervening transform hides prior map", source: `{ schema: "Missing" } -> test.transform -> test.action`},
		{name: "fallback joins identical known fields", source: `({ schema: "Missing" } || { schema: "Missing" }) -> test.action`, wantError: `unknown schema "Missing"`},
		{name: "fallback does not guess differing values", source: `({ schema: "Missing" } || { schema: "Local" }) -> test.action`},
		{name: "conditional joins identical known fields", source: `(true ? { schema: "Missing" } : { schema: "Missing" }) -> test.action`, wantError: `unknown schema "Missing"`},
		{name: "parallel branch output is not treated as a map", source: `({ schema: "Missing" } -> test.transform & { schema: "Local" } -> test.transform) -> test.action`},
		{name: "parallel branches validate independently", source: `({ schema: "Missing" } -> test.action & { schema: "Local" } -> test.action)`, wantError: `unknown schema "Missing"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, compileErr := compile.Do(context.Background(), compiler.CompileReq{
				Source: tc.source,
				Name:   "piped-reference.nflow",
			})
			if tc.wantError != "" {
				if compileErr == nil || !strings.Contains(compileErr.Error(), tc.wantError) {
					t.Fatalf("compile error = %v, want substring %q", compileErr, tc.wantError)
				}
				if tc.wantLine != 0 {
					position, ok := compiler.PositionOf(compileErr)
					if !ok || position.File != "piped-reference.nflow" || position.Line != tc.wantLine || position.Col != tc.wantColumn {
						t.Fatalf("error position = (%+v, %t), want piped-reference.nflow:%d:%d; error: %v", position, ok, tc.wantLine, tc.wantColumn, compileErr)
					}
				}
				return
			}
			if compileErr != nil {
				t.Fatalf("compile: %v", compileErr)
			}
			if tc.name != "valid literal map field" {
				return
			}
			output, runErr := action.InvokeAny(context.Background(), result.Program, nil)
			if runErr != nil {
				t.Fatalf("run compiled map pipeline: %v", runErr)
			}
			payload, ok := output.(map[string]any)
			if !ok || payload["schema"] != "Local" || payload["prompt"] != "hello" {
				t.Fatalf("pipeline output = %#v, want piped map fields", output)
			}
		})
	}
}
