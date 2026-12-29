package on_error

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
)

func runDirective(tb testing.TB, lines ...string) (map[string]any, error) {
	tb.Helper()
	out := map[string]any{}
	_, err := handleDirective(context.Background(), compiler.DirectiveReq{
		Lines: lines,
		I:     0,
		Out:   out,
		File:  "<test>",
	})
	return out, err
}

func resolveTarget(cfg Config, env map[string]any) string {
	conditions, err := compileRulesWithExpressionCompiler(cfg, nil)
	if err != nil {
		panic(err)
	}
	return resolveTargetWithConditionsContext(context.Background(), cfg, env, conditions)
}

func TestDirective_SingleRule(t *testing.T) {
	t.Parallel()
	out, err := runDirective(t,
		`@on_error {`,
		`  when error.kind == "Timeout" -> runtime.noop`,
		`}`,
	)
	ktest.RequireNoError(t, err)

	cfg, ok := out["on_error"].(Config)
	ktest.RequireCondition(t, ok, "on_error type = %T, want Config", out["on_error"])
	ktest.RequireEqual(t, len(cfg.Rules), 1)
	ktest.RequireEqual(t, cfg.Rules[0].Condition, `error.kind == "Timeout"`)
	ktest.RequireEqual(t, cfg.Rules[0].Target, "runtime.noop")
}

func TestDirective_MultipleRulesAndElse(t *testing.T) {
	t.Parallel()
	out, err := runDirective(t,
		`@on_error {`,
		`  when error.kind == "Timeout" -> a`,
		`  when error.kind == "NotFound" -> b`,
		`  else -> fallback`,
		`}`,
	)
	ktest.RequireNoError(t, err)

	cfg, ok := out["on_error"].(Config)
	ktest.RequireCondition(t, ok, "on_error = %T, want Config", out["on_error"])
	ktest.RequireEqual(t, len(cfg.Rules), 2)
	ktest.RequireEqual(t, cfg.ElseTarget, "fallback")
}

func TestDirective_InvalidLine(t *testing.T) {
	t.Parallel()
	_, err := runDirective(t,
		`@on_error {`,
		`  badline`,
		`}`,
	)
	ktest.RequireErrorContains(t, err, "expected 'when")
}

func TestDirective_WhenWithoutArrow(t *testing.T) {
	t.Parallel()
	_, err := runDirective(t,
		`@on_error {`,
		`  when error.kind == "X"`,
		`}`,
	)
	ktest.RequireErrorContains(t, err, "invalid when clause")
}

func TestDirective_RejectsInvalidWhenConditionAtBodyLine(t *testing.T) {
	t.Parallel()
	_, err := runDirective(t,
		`@on_error {`,
		`  when error.kind == -> runtime.noop`,
		`}`,
	)
	ktest.RequireErrorContains(t, err, "invalid when condition")
	position, ok := compiler.PositionOf(err)
	ktest.RequireCondition(t, ok, "error has no source position: %v", err)
	ktest.RequireEqual(t, position.File, "<test>")
	ktest.RequireEqual(t, position.Line, 2)
}

func TestDirectivePositionsTrackRepeatedInlineEntries(t *testing.T) {
	t.Parallel()
	source := `@on_error { when error.kind == "Timeout" -> runtime.noop, when error.kind == "Validation" -> runtime.noop }`
	out, err := runDirective(t, source)
	ktest.RequireNoError(t, err)
	cfg, ok := out["on_error"].(Config)
	ktest.RequireCondition(t, ok, "on_error type = %T, want Config", out["on_error"])
	ktest.RequireLen(t, cfg.Rules, 2)
	wantColumns := []int{strings.Index(source, "when") + 1, strings.LastIndex(source, "when") + 1}
	for index, rule := range cfg.Rules {
		ktest.RequireEqual(t, rule.Position.File, "<test>")
		ktest.RequireEqual(t, rule.Position.Line, 1)
		ktest.RequireEqual(t, rule.Position.Col, wantColumns[index])
	}
}

func TestResolveTarget(t *testing.T) {
	t.Parallel()
	cfg := Config{
		Rules: []Rule{
			{Condition: `error.kind == "Timeout"`, Target: "timeout_target"},
			{Condition: `error.kind == "NotFound"`, Target: "notfound_target"},
		},
		ElseTarget: "fallback",
	}

	cases := []struct {
		name string
		kind string
		want string
	}{
		{"timeout", "Timeout", "timeout_target"},
		{"notfound", "NotFound", "notfound_target"},
		{"other falls to else", "Internal", "fallback"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]any{"error": map[string]any{"kind": c.kind, "message": "x"}}
			ktest.RequireEqual(t, resolveTarget(cfg, env), c.want)
		})
	}
}

func TestResolveTarget_NoMatchNoElse(t *testing.T) {
	t.Parallel()
	cfg := Config{
		Rules: []Rule{{Condition: `error.kind == "Timeout"`, Target: "x"}},
	}
	env := map[string]any{"error": map[string]any{"kind": "Internal", "message": "x"}}
	ktest.RequireEqual(t, resolveTarget(cfg, env), "")
}

func TestDirective_TrailingCommentOnRule(t *testing.T) {
	t.Parallel()
	out, err := runDirective(t,
		`@on_error {`,
		`  when error.kind == "Timeout" -> runtime.noop  # timeout path`,
		`  else -> error.info  # fallback`,
		`}`,
	)
	ktest.RequireNoError(t, err)

	cfg, ok := out["on_error"].(Config)
	ktest.RequireCondition(t, ok, "got %T, want Config", out["on_error"])
	ktest.RequireLen(t, cfg.Rules, 1)
	ktest.RequireEqual(t, cfg.Rules[0].Target, "runtime.noop")
	ktest.RequireEqual(t, cfg.ElseTarget, "error.info")
}

func TestDirectiveRejectsKeywordPrefixes(t *testing.T) {
	t.Parallel()
	for _, rule := range []string{`elsewhere -> runtime.noop`, `whenx error.kind -> runtime.noop`} {
		_, err := runDirective(t, `@on_error {`, rule, `}`)
		ktest.RequireCondition(t, err != nil, "accepted clause keyword prefix %q", rule)
	}
}
