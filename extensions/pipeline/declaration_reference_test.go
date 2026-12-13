package pipeline_test

import (
	"context"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestChildPipelineResolvesInheritedSchemaDeclarationReference(t *testing.T) {
	t.Parallel()
	var received any
	actionUnderTest := action.New("test.schema_reference", func(_ context.Context, request any) (any, error) {
		received = request
		return request, nil
	}).Build()
	declarationBundle := compiler.Bundle{
		ID:        "declaration-reference-test",
		Libraries: []action.Library{{Name: "test", Actions: []action.AnyAction{actionUnderTest}}},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"test.schema_reference": {{
				Name:            "schema",
				Kind:            compiler.ArgString,
				DeclarationKind: "schema",
			}},
		},
	}
	bundles := append(native.Bundles(), declarationBundle)
	config, err := runner.BuildConfig(bundles)
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	source := `@schema Parent {
  Value string
}
@pipeline child
  test.schema_reference(schema: Parent)
@end
pipeline.child
`
	result, err := runner.Execute(t.Context(), config, source, "inherited-schema-reference.nflow", nil)
	if err != nil {
		t.Fatalf("execute child pipeline with inherited schema reference: %v", err)
	}
	request, ok := received.(map[string]any)
	if !ok {
		t.Fatalf("action request = %T (%#v), want map[string]any", received, received)
	}
	if got := request["schema"]; got != "Parent" {
		t.Fatalf("runtime schema argument = %#v, want string Parent", got)
	}
	if result.Output == nil {
		t.Fatal("child pipeline returned nil output")
	}
}
