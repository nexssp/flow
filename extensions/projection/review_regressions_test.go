package projection

import (
	"reflect"
	"strings"
	"testing"

	"github.com/expr-lang/expr/parser"

	"github.com/nexssp/flow/compiler"
)

type plainGoSpreadInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

func TestProjectionSpreadFallsBackForPlainGoStruct(t *testing.T) {
	tree, err := parser.Parse(`__spread__(state, { extra: 1 })`)
	if err != nil {
		t.Fatalf("parse spread expression: %v", err)
	}
	got := projectionOutputTypeWithStaticTypes(tree.Node, map[string]reflect.Type{
		"state": reflect.TypeFor[plainGoSpreadInput](),
	})
	if got != reflect.TypeFor[map[string]any]() {
		t.Fatalf("spread output type = %v, want map[string]any for a plain Go struct base", got)
	}
}

func TestProjectionLocalLetCannotOperateOnSecret(t *testing.T) {
	ctx := compiler.TypeAnalysisContext{
		Input: compiler.TypeDescriptor{Type: reflect.TypeFor[secretExpressionInput]()},
	}
	if _, err := analyzeProjectionTypes(`let credential = .api_key; value: credential`, compiler.Position{}, ctx, nil, nil, ""); err != nil {
		t.Fatalf("secret pass-through through a local let was rejected: %v", err)
	}
	for _, source := range []string{
		`let credential = .api_key; value: credential + "suffix"`,
		`let credential = .api_key; value: string(credential)`,
	} {
		if _, err := analyzeProjectionTypes(source, compiler.Position{}, ctx, nil, nil, ""); err == nil || !strings.Contains(err.Error(), "secret values cannot be") {
			t.Errorf("expression %q error = %v, want secret-operation rejection", source, err)
		}
	}
}

func TestProjectionSpreadRejectsNonMapSource(t *testing.T) {
	_, err := NewExprEvaluator()(t.Context(), Request{Raw: `..., extra: 1`, Input: 42})
	if err == nil || !strings.Contains(err.Error(), "spread source must be an object") {
		t.Fatalf("non-map spread error = %v, want object-type error", err)
	}
}
