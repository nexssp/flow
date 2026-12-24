package compiler

import (
	"context"
	"strings"
	"testing"
)

func TestCompileRuntimeExpressionInterpolationComments(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "block comment", source: `f"${1 /* } */ + 2}"`},
		{name: "line comment", source: "f\"${1 // }\n + 2}\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program, err := CompileRuntimeExpression(tc.source, Position{}, nil)
			if err != nil {
				t.Fatalf("CompileRuntimeExpression: %v", err)
			}
			got, err := program.Evaluate(context.Background(), nil)
			if err != nil {
				t.Fatalf("evaluate interpolated expression: %v", err)
			}
			if got != "3" {
				t.Fatalf("result = %#v, want %q", got, "3")
			}
		})
	}
}

func TestRewriteInterpolatedStrings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		source  string
		want    string
		wantErr string
	}{
		{
			name:   "expression without interpolation is unchanged",
			source: `name + " suffix"`,
			want:   `name + " suffix"`,
		},
		{
			name:   "double quoted interpolation",
			source: `f"hello ${name}"`,
			want:   `("hello " + string((name)))`,
		},
		{
			name:   "single quoted interpolation",
			source: `f'hello ${name}'`,
			want:   `('hello ' + string((name)))`,
		},
		{
			name:   "literal only",
			source: `f"hello"`,
			want:   `"hello"`,
		},
		{
			name:   "escaped dollar",
			source: `f"cost \$5 (${count})"`,
			want:   `("cost $5 (" + string((count)) + ")")`,
		},
		{
			name:   "braces in interpolation",
			source: `f"total ${len(items)} end"`,
			want:   `("total " + string((len(items))) + " end")`,
		},
		{
			name:   "brace in block comment",
			source: `f"${1 /* } */ + 2}"`,
			want:   `(string((1 /* } */ + 2)))`,
		},
		{
			name:   "brace in line comment",
			source: "f\"${1 // }\n + 2}\"",
			want:   "(string((1 // }\n + 2)))",
		},
		{
			name:   "comment is untouched",
			source: "# f\"${name}\"\nname",
			want:   "# f\"${name}\"\nname",
		},
		{
			name:   "ordinary quoted string is untouched",
			source: `"f\"${name}\""`,
			want:   `"f\"${name}\""`,
		},
		{
			name:   "identifier suffix is not an f-string",
			source: `suffixf"${name}"`,
			want:   `suffixf"${name}"`,
		},
		{
			name:    "unterminated interpolation",
			source:  `f"oops ${name`,
			wantErr: "unclosed interpolation",
		},
		{
			name:    "empty interpolation",
			source:  `f"oops ${}"`,
			wantErr: "empty interpolation",
		},
		{
			name:    "unterminated string",
			source:  `f"oops ${name}`,
			wantErr: "unterminated interpolated string",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := RewriteInterpolatedStrings(tc.source)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("RewriteInterpolatedStrings error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("RewriteInterpolatedStrings error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("RewriteInterpolatedStrings = %q, want %q", got, tc.want)
			}
		})
	}
}
