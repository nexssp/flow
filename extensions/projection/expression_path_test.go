package projection

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestBuildProgramSource_PathShorthandAndPathSpread(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "path shorthand",
			raw:  `.state.current.attempt.attempt_id, .state.current.attempt.model`,
			want: `{ attempt_id: state.current.attempt.attempt_id, model: state.current.attempt.model }`,
		},
		{
			name: "current-value path spread with explicit override",
			raw:  `... .state, status: "active"`,
			want: `__spread__(state, { status: "active" })`,
		},
		{
			name: "input path spread with explicit override",
			raw:  `...input.state, status: "active"`,
			want: `__spread__(input.state, { status: "active" })`,
		},
		{
			name: "input path spread without overrides",
			raw:  `...input.state`,
			want: `input.state`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := buildProgramSource(tc.raw)
			if err != nil {
				t.Fatalf("buildProgramSource: %v", err)
			}
			if got != tc.want {
				t.Fatalf("buildProgramSource = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildProgramSourceRejectsWhitespaceBeforeInputPathSpread(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`... input.state`, "...\tinput.state"} {
		if _, err := buildProgramSource(raw); err == nil || !strings.Contains(err.Error(), "no whitespace") {
			t.Errorf("buildProgramSource(%q) error = %v, want input-path spread whitespace error", raw, err)
		}
	}
}

func TestBuildProgramSourceRejectsDuplicateDerivedProjectionKeys(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`.user.id, id: .other`,
		`id: .other, .user.id`,
		`nested: { .user.id, id: .other }`,
	} {
		if _, err := buildProgramSource(raw); err == nil || !strings.Contains(err.Error(), `duplicate key "id"`) {
			t.Errorf("buildProgramSource(%q) error = %v, want duplicate key", raw, err)
		}
	}
}

type hashPlaceholderProjectionInput struct {
	Existing string
}

func TestValidateBareProjectionIdentifiersContinuesAfterHashInsideCall(t *testing.T) {
	t.Parallel()
	err := validateBareProjectionIdentifiers(
		`trim(#) + missing_field`,
		map[string]reflect.Type{expressionRootName: reflect.TypeFor[hashPlaceholderProjectionInput]()},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), `"missing_field"`) {
		t.Fatalf("validateBareProjectionIdentifiers() error = %v, want missing_field error", err)
	}
}

func TestProjectionUsedBindingReferencesContinuesAfterHashInsideCall(t *testing.T) {
	t.Parallel()
	references := projectionUsedBindingReferences(`map(fn(#, tool.name))`, []string{"tool"})
	if len(references) != 1 || references[0].name != "tool" {
		t.Fatalf("projectionUsedBindingReferences() = %#v, want one tool reference", references)
	}
}

func TestDashedProjectionPathsCompileAndEvaluate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		raw    string
		input  map[string]any
		source string
		want   map[string]any
	}{
		{
			name:   "nested dashed key",
			raw:    `.meta.trace-id`,
			input:  map[string]any{"meta": map[string]any{"trace-id": "nested"}},
			source: `{ "trace-id": meta["trace-id"] }`,
			want:   map[string]any{"trace-id": "nested"},
		},
		{
			name:   "root dashed key",
			raw:    `.trace-id`,
			input:  map[string]any{"trace-id": "root"},
			source: `{ "trace-id": __root__["trace-id"] }`,
			want:   map[string]any{"trace-id": "root"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := buildProgramSource(tc.raw)
			if err != nil {
				t.Fatalf("buildProgramSource: %v", err)
			}
			if source != tc.source {
				t.Fatalf("buildProgramSource = %q, want %q", source, tc.source)
			}
			got, err := NewExprEvaluator()(context.Background(), Request{Raw: tc.raw, Input: tc.input})
			if err != nil {
				t.Fatalf("projection evaluation: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("projection result = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestBuildProgramSource_DashedPathUsesMapSelector(t *testing.T) {
	got, err := buildProgramSource(`.meta.trace-id`)
	if err != nil {
		t.Fatalf("buildProgramSource: %v", err)
	}
	if got != `{ "trace-id": meta["trace-id"] }` {
		t.Fatalf("buildProgramSource = %q", got)
	}
}
