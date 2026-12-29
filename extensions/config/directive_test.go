package config

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	compiler "github.com/nexssp/flow/compiler"
)

// runConfig feeds a sequence of lines to handleConfig and returns the
// accumulated meta["config"] map.
func runConfig(tb testing.TB, lines ...string) map[string]string {
	tb.Helper()
	out := map[string]any{}
	for next := 0; next < len(lines); {
		res, err := handleConfig(context.Background(), compiler.DirectiveReq{
			Lines: lines,
			I:     next,
			Out:   out,
			File:  "<test>",
		})
		ktest.RequireNoError(tb, err)
		next = res.Next
	}
	cfg, _ := out["config"].(map[string]string)
	return cfg
}

func TestConfig_SingleLine(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t, `@config:strict=true`)
	ktest.RequireEqual(t, cfg["strict"], "true")
}

func TestParseConfigLineHelper(t *testing.T) {
	t.Parallel()
	cfg := map[string]string{}
	ktest.RequireNoError(t, parseConfigLine(`retries: 3 :cli="r,retries"`, cfg))
	ktest.RequireEqual(t, cfg["retries"], "3")
}

func TestConfig_QuotedValue(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t, `@config:key="value"`)
	ktest.RequireEqual(t, cfg["key"], "value")
}

func TestConfig_InlineBlock(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t, `@config { retries: 3, timeout: "10s" }`)
	ktest.RequireEqual(t, cfg["retries"], "3")
	ktest.RequireEqual(t, cfg["timeout"], "10s")
}

func TestConfig_MultiLineBlock(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t,
		`@config {`,
		`  retries: 3`,
		`  timeout: "10s"`,
		`}`,
	)
	ktest.RequireEqual(t, cfg["retries"], "3")
	ktest.RequireEqual(t, cfg["timeout"], "10s")
}

func TestConfig_BlockStripsInlineModifiers(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t,
		`@config {`,
		`  retries: 3     :cli="r,retries" :desc="Max attempts"`,
		`}`,
	)
	ktest.RequireEqual(t, cfg["retries"], "3")
}

func TestConfig_PreservesCLIFlagAndDescriptionMetadata(t *testing.T) {
	t.Parallel()
	out := map[string]any{}
	lines := []string{
		`@config {`,
		`  retries: 3 :cli="r,retries" :desc="Max attempts"`,
		`  timeout: "500ms" :cli="t"`,
		`}`,
	}
	for next := 0; next < len(lines); {
		res, err := handleConfig(context.Background(), compiler.DirectiveReq{Lines: lines, I: next, Out: out, File: "<test>"})
		ktest.RequireNoError(t, err)
		next = res.Next
	}
	flags := CLIFlagsFromMeta(out)
	ktest.RequireEqual(t, flags["retries"].Aliases, []string{"r", "retries"})
	ktest.RequireEqual(t, flags["retries"].Usage, "Max attempts")
	ktest.RequireEqual(t, flags["timeout"].Aliases, []string{"t"})
}

func TestConfig_Accumulates(t *testing.T) {
	t.Parallel()
	cfg := runConfig(t,
		`@config:strict=true`,
		`@config:silent=coverage`,
	)
	ktest.RequireEqual(t, cfg["strict"], "true")
	ktest.RequireEqual(t, cfg["silent"], "coverage")
}

func TestConfigRejectsUnclosedBlockDespiteQuotedBrace(t *testing.T) {
	t.Parallel()
	_, err := handleConfig(context.Background(), compiler.DirectiveReq{Lines: []string{`@config {`, `  label: "}"`}, I: 0, Out: map[string]any{}, File: "config.nflow"})
	ktest.RequireErrorContains(t, err, "config.nflow:1")
	ktest.RequireErrorContains(t, err, "unclosed")
}

func TestConfigRejectsMalformedAndReservedKeys(t *testing.T) {
	t.Parallel()
	for _, line := range []string{`@config:=value`, `@config:@reserved=value`, `@config:bad key=value`} {
		_, err := handleConfig(context.Background(), compiler.DirectiveReq{Lines: []string{line}, I: 0, Out: map[string]any{}, File: "config.nflow"})
		ktest.RequireCondition(t, err != nil, "accepted malformed config line %q", line)
	}
}

func TestConfigBlockErrorUsesOffendingEntrySourcePosition(t *testing.T) {
	_, err := handleConfig(context.Background(), compiler.DirectiveReq{
		Lines: []string{`@config {`, `  bad key: value`, `}`},
		I:     0,
		Out:   map[string]any{},
		File:  "config.nflow",
	})
	ktest.RequireErrorContains(t, err, "config.nflow:2:3")
	ktest.RequireErrorContains(t, err, "invalid key")
	if strings.Contains(err.Error(), "<input>:") {
		t.Fatalf("config diagnostic contains nested dummy source position: %v", err)
	}
}

func TestStripInlineModifiers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{`3`, `3`},
		{`3 :cli="r"`, `3`},
		{`"10s" :cli="t"`, `"10s"`},
		{`"value : with colon"`, `"value : with colon"`},
		{`no modifiers`, `no modifiers`},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			t.Parallel()
			ktest.RequireEqual(t, stripInlineModifiers(c.in), c.want)
		})
	}
}
