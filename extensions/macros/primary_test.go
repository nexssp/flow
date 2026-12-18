package macros

import (
	"context"
	"fmt"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
)

// newTestParser builds a parser with only the macroPrimary wired.
func newTestParser(tb testing.TB, byName map[string]Declaration, source string) *compiler.Parser {
	tb.Helper()
	return compiler.NewParserWithFileOffset(
		tb.Context(),
		compiler.NewOperatorTable(),
		compiler.NewPrimaryExtensionTable(&macroPrimary{byName: byName}),
		source,
		"<test>",
		0,
	)
}

func TestPrimary_Identity(t *testing.T) {
	t.Parallel()
	m := &macroPrimary{}
	ktest.RequireEqual(t, m.Name(), "macros.expand")
	ktest.RequireEqual(t, m.TokenType(), compiler.TokAtPrompt)
}

func TestPrimary_UnknownMacro(t *testing.T) {
	t.Parallel()
	_, err := newTestParser(t, map[string]Declaration{}, `@nope()`).Parse()
	ktest.RequireErrorContains(t, err, "unknown macro")
}

func TestPrimary_ExpansionDepthLimit(t *testing.T) {
	declarations := make(map[string]Declaration, maxMacroDepth+1)
	declarations["m0"] = Declaration{Name: "m0", Body: `"ok"`}
	for i := 1; i <= maxMacroDepth; i++ {
		name := fmt.Sprintf("m%d", i)
		declarations[name] = Declaration{Name: name, Body: fmt.Sprintf("@m%d()", i-1)}
	}

	_, err := newTestParser(t, declarations, fmt.Sprintf("@m%d()", maxMacroDepth)).Parse()
	ktest.RequireErrorContains(t, err, "macro @m0: expansion depth exceeded")
}

func TestPrimary_NilParserContext(t *testing.T) {
	t.Parallel()
	var nilContext context.Context
	p := compiler.NewParserWithFileOffset(
		nilContext,
		compiler.NewOperatorTable(),
		compiler.NewPrimaryExtensionTable(&macroPrimary{
			byName: map[string]Declaration{
				"identity": {Name: "identity", Body: `"ok"`},
			},
		}),
		`@identity()`,
		"<test>",
		0,
	)

	expr, err := p.Parse()
	ktest.RequireNoError(t, err)
	ktest.RequireNotNil(t, expr)
}

func TestSubParseWithNilContextInheritsParent(t *testing.T) {
	t.Parallel()
	var nilContext context.Context
	depth := maxMacroDepth
	ctx := expansionDepthKey.With(t.Context(), &depth)
	p := compiler.NewParserWithFileOffset(
		ctx,
		compiler.NewOperatorTable(),
		compiler.NewPrimaryExtensionTable(&macroPrimary{
			byName: map[string]Declaration{
				"inner": {Name: "inner", Body: `"ok"`},
			},
		}),
		"noop",
		"<test>",
		0,
	)

	_, err := p.SubParseWithContext(nilContext, `@inner()`)
	ktest.RequireErrorContains(t, err, "expansion depth exceeded")
}

func TestSubstituteParams(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		body   string
		params []string
		args   []string
		want   string
	}{
		{"single", `$v`, []string{"v"}, []string{`"hi"`}, `"hi"`},
		{"multiple", `$a -> $b`, []string{"a", "b"}, []string{"runtime.noop", "runtime.debug"}, `runtime.noop -> runtime.debug`},
		{"missing arg", `$a -> $b`, []string{"a", "b"}, []string{"noop"}, `noop -> $b`},
		{"repeated", `$v + $v`, []string{"v"}, []string{"1"}, `1 + 1`},
		{"name boundary", `$v + $value`, []string{"v"}, []string{"1"}, `1 + $value`},
		{"no params", `noop`, nil, nil, `noop`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ktest.RequireEqual(t, substituteParams(c.body, c.params, c.args), c.want)
		})
	}
}

func TestReadArgs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		source string
		body   string
		params []string
	}{
		{"no parens", `@echo`, `"default"`, nil},
		{"empty parens", `@echo()`, `"default"`, nil},
		{"single arg", `@echo("x")`, `$v`, []string{"v"}},
		{"comma in quotes", `@echo("a,b")`, `$v`, []string{"v"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			byName := map[string]Declaration{
				"echo": {Name: "echo", Params: c.params, Body: c.body},
			}
			expr, err := newTestParser(t, byName, c.source).Parse()
			ktest.RequireNoError(t, err)
			ktest.RequireCondition(t, expr != nil, "nil expr")
		})
	}
}

func TestReadArgs_RejectsInvalidCharacter(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"ignore": {Name: "ignore", Params: []string{"value"}, Body: `runtime.noop`},
	}
	_, err := newTestParser(t, byName, `@ignore(§)`).Parse()
	ktest.RequireErrorContains(t, err, "unexpected character")
}

func TestReadArgs_PreservesExpressionPunctuation(t *testing.T) {
	t.Parallel()
	p := newTestParser(t, nil, `@unused(.score >= 50)`)
	p.Advance() // consume @unused
	args, err := readArgs(p)
	ktest.RequireNoError(t, err)
	ktest.RequireEqual(t, args, []string{`.score >= 50`})
}

func TestArgumentMapScannersTreatBackticksAsRaw(t *testing.T) {
	t.Parallel()

	call := "call(`prefix\\` + `)`, next)"
	end, body, ok := readCallBody(call, 4)
	ktest.RequireEqual(t, ok, true)
	ktest.RequireEqual(t, end, len(call))
	ktest.RequireEqual(t, body, "`prefix\\` + `)`, next")

	entries := splitArgumentEntries("value: `prefix\\` + `,`, next: 1")
	ktest.RequireEqual(t, entries, []string{
		"value: `prefix\\` + `,`",
		" next: 1",
	})
}

func TestPrimaryQualifiedMacroCall(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"reporting.echo": {
			Name:   "echo",
			Params: []string{"value"},
			Body:   `runtime.noop(value: $value)`,
		},
	}
	expr, err := newTestParser(t, byName, `reporting.@echo("qualified")`).Parse()
	ktest.RequireNoError(t, err)
	atom, ok := expr.(*compiler.Atom)
	ktest.RequireCondition(t, ok, "expected atom, got %T", expr)
	ktest.RequireEqual(t, atom.Args["value"].Str, "qualified")
}

func TestPrimaryMacroRequiresExactArity(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"echo": {Name: "echo", Params: []string{"value"}, Body: `runtime.noop`},
	}
	for _, tc := range []struct {
		source string
		want   string
	}{
		{source: `@echo()`, want: "received 0 arguments, want exactly 1"},
		{source: `@echo("one", "two")`, want: "received 2 arguments, want exactly 1"},
	} {
		_, err := newTestParser(t, byName, tc.source).Parse()
		ktest.RequireErrorContains(t, err, tc.want)
	}
}

func TestArgumentMapMacroSplicesEntries(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"stats_config": {
			Name:   "stats_config",
			Params: []string{"field"},
			Body:   "$field: @config.stats_$field",
		},
	}
	parsed, err := newTestParser(t, byName,
		`runtime.noop ( @stats_config(tree_only), @stats_config(full_tree) )`).Parse()
	ktest.RequireNoError(t, err)
	atom, ok := parsed.(*compiler.Atom)
	ktest.RequireCondition(t, ok, "expected atom, got %T", parsed)
	ktest.RequireEqual(t, atom.Args["tree_only"].Kind, compiler.ValueRef)
	ktest.RequireEqual(t, atom.Args["tree_only"].Ref, "config.stats_tree_only")
	ktest.RequireEqual(t, atom.Args["full_tree"].Ref, "config.stats_full_tree")
}

func TestArgumentMapMacroRejectsEmptyArgumentSlots(t *testing.T) {
	t.Parallel()
	for _, source := range []string{
		`runtime.noop ( @pair(one,,three) )`,
		`runtime.noop ( @pair(one,) )`,
		`runtime.noop ( @pair(,two) )`,
	} {
		_, err := newTestParser(t, map[string]Declaration{
			"pair": {Name: "pair", Params: []string{"first", "second", "third"}, Body: "$first: 1"},
		}, source).Parse()
		ktest.RequireErrorContains(t, err, "empty argument in macro call")
	}
}

func TestArgumentMapMacroBindsArgumentsPositionally(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"pair": {Name: "pair", Params: []string{"first", "second"}, Body: "$first: $second"},
	}
	parsed, err := newTestParser(t, byName, `runtime.noop ( @pair(left, "right") )`).Parse()
	ktest.RequireNoError(t, err)
	atom, ok := parsed.(*compiler.Atom)
	ktest.RequireCondition(t, ok, "expected atom, got %T", parsed)
	ktest.RequireEqual(t, atom.Args["left"].Str, "right")
}

func TestArgumentMapQualifiedMacroSplicesEntries(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"reporting.stats_config": {
			Name:       "stats_config",
			Params:     []string{"field"},
			ParamKinds: []string{"Identifier"},
			Body:       `$field: 7`,
		},
	}
	parsed, err := newTestParser(t, byName, `runtime.noop ( reporting.@stats_config(tree_only) )`).Parse()
	ktest.RequireNoError(t, err)
	atom, ok := parsed.(*compiler.Atom)
	ktest.RequireCondition(t, ok, "expected atom, got %T", parsed)
	ktest.RequireEqual(t, atom.Args["tree_only"].Num, float64(7))
}

func TestArgumentMapMacroExpansionSkipsStringsAndComments(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"field": {Name: "field", Params: []string{"key"}, Body: "$key: 7"},
	}
	parsed, err := newTestParser(t, byName, "runtime.noop (\n"+
		`  text: "@field(hidden) # )",`+"\n"+
		"  # @field(commented) )\n"+
		"  @field(real)\n"+
		")").Parse()
	ktest.RequireNoError(t, err)
	atom, ok := parsed.(*compiler.Atom)
	ktest.RequireCondition(t, ok, "expected atom, got %T", parsed)
	ktest.RequireEqual(t, atom.Args["text"].Str, "@field(hidden) # )")
	ktest.RequireEqual(t, atom.Args["real"].Num, float64(7))
	ktest.RequireEqual(t, len(atom.Args), 2)
}

func TestArgumentMapMacroDuplicateKeyStillFails(t *testing.T) {
	t.Parallel()
	byName := map[string]Declaration{
		"field": {Name: "field", Params: []string{"key"}, Body: "$key: 7"},
	}
	_, err := newTestParser(t, byName, `runtime.noop ( @field(foo), foo: 8 )`).Parse()
	ktest.RequireErrorContains(t, err, "duplicate key \"foo\"")
}

func TestArgumentMapMacroReportsUnknownInvocation(t *testing.T) {
	t.Parallel()
	_, err := newTestParser(t, nil, `runtime.noop ( @missing() )`).Parse()
	ktest.RequireErrorContains(t, err, "unknown macro @missing")
}

func TestPrimary_FlagRefParsesAsValueReference(t *testing.T) {
	t.Parallel()
	expr, err := newTestParser(t, map[string]Declaration{}, `@flag.endpoint`).Parse()
	ktest.RequireNoError(t, err)
	value, ok := expr.(*compiler.ValueExpr)
	if !ok || value.Value == nil || value.Value.Kind != compiler.ValueRef || value.Value.Ref != "flag.endpoint" {
		t.Fatalf("expression = %#v, want direct flag reference", expr)
	}
}

func TestPrimary_ConfigRefIsNotReportedAsMacro(t *testing.T) {
	t.Parallel()
	_, err := newTestParser(t, map[string]Declaration{}, `@config.db_url`).Parse()
	ktest.RequireErrorContains(t, err, "config reference, not a macro")
}
