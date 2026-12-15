package schema

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"
)

func TestToJSONSchemaWithOptionsRecursesAndPreservesFieldShapes(t *testing.T) {
	t.Parallel()

	child := Schema{Name: "Child", Fields: []Field{
		{Name: "State", JSONName: "state", Kind: KindString, Required: true, EnumValues: []string{"ready", "done"}},
		{Name: "Score", JSONName: "score", Kind: KindInt},
	}}
	parent := Schema{Name: "Parent", Fields: []Field{
		{Name: "Child", JSONName: "child", Kind: KindStruct, NestedSchema: &child},
		{Name: "Items", JSONName: "items", Kind: KindStruct, Slice: true, NestedSchema: &child},
		{Name: "Count", JSONName: "count", Kind: KindInt, Required: true},
		{Name: "Labels", JSONName: "labels", Kind: KindString, Slice: true, EnumValues: []string{"short", "long"}},
		{Name: "OptionalState", JSONName: "optional_state", Kind: KindString, Pointer: true, EnumValues: []string{"ready", "done"}},
		{Name: "Duration", JSONName: "duration", Kind: KindDuration},
		{Name: "Metadata", JSONName: "metadata", Kind: KindAny, Map: true},
		{Name: "Optional", JSONName: "optional", Kind: KindString, Pointer: true},
	}}

	got := ToJSONSchemaWithOptions(parent, JSONSchemaOptions{Strict: true})
	ktest.RequireEqual[any](t, got["type"], "object")
	ktest.RequireEqual[any](t, got["additionalProperties"], false)

	properties := schemaMap(t, got["properties"])
	childSchema := schemaMap(t, properties["child"])
	ktest.RequireEqual[any](t, childSchema["type"], "object")
	ktest.RequireEqual[any](t, childSchema["additionalProperties"], false)
	childProperties := schemaMap(t, childSchema["properties"])
	state := schemaMap(t, childProperties["state"])
	ktest.RequireEqual[any](t, state["type"], "string")
	ktest.RequireEqual[any](t, state["enum"], []string{"ready", "done"})
	ktest.RequireEqual[any](t, schemaMap(t, childProperties["score"])["type"], "number")
	ktest.RequireEqual[any](t, childSchema["required"], []string{"state"})

	items := schemaMap(t, properties["items"])
	ktest.RequireEqual[any](t, items["type"], "array")
	itemSchema := schemaMap(t, items["items"])
	ktest.RequireEqual[any](t, itemSchema["additionalProperties"], false)
	itemProperties := schemaMap(t, itemSchema["properties"])
	ktest.RequireEqual[any](t, schemaMap(t, itemProperties["score"])["type"], "number")

	ktest.RequireEqual[any](t, schemaMap(t, properties["count"])["type"], "number")
	labels := schemaMap(t, properties["labels"])
	ktest.RequireEqual[any](t, schemaMap(t, labels["items"])["enum"], []string{"short", "long"})
	optionalState := schemaMap(t, properties["optional_state"])
	ktest.RequireEqual[any](t, optionalState["type"], []string{"string", "null"})
	ktest.RequireEqual[any](t, optionalState["enum"], []any{"ready", "done", nil})
	ktest.RequireEqual[any](t, schemaMap(t, properties["duration"])["type"], "integer")
	metadata := schemaMap(t, properties["metadata"])
	ktest.RequireEqual[any](t, metadata["type"], "object")
	ktest.RequireEqual[any](t, metadata["additionalProperties"], true)
	optional := schemaMap(t, properties["optional"])
	ktest.RequireEqual[any](t, optional["type"], []string{"string", "null"})
	ktest.RequireEqual[any](t, got["required"], []string{"count"})
}

func TestToJSONSchemaKeepsLegacyNonStrictDefaultAndRecurses(t *testing.T) {
	t.Parallel()

	child := Schema{Name: "Child", Fields: []Field{{Name: "Value", JSONName: "value", Kind: KindInt}}}
	parent := Schema{Name: "Parent", Fields: []Field{{
		Name: "Child", JSONName: "child", Kind: KindStruct, NestedSchema: &child,
	}}}

	got := ToJSONSchema(parent)
	if _, exists := got["additionalProperties"]; exists {
		t.Fatal("legacy ToJSONSchema default unexpectedly closes the root object")
	}
	childSchema := schemaMap(t, schemaMap(t, got["properties"])["child"])
	if _, exists := childSchema["additionalProperties"]; exists {
		t.Fatal("legacy ToJSONSchema default unexpectedly closes the nested object")
	}
	childProperties := schemaMap(t, childSchema["properties"])
	ktest.RequireEqual[any](t, schemaMap(t, childProperties["value"])["type"], "number")
}

func TestJSONSchemaBindingCopiesSchema(t *testing.T) {
	t.Parallel()

	input := Schema{Name: "Input", Fields: []Field{{
		Name: "Token", JSONName: "token", Kind: KindSecret, Required: true,
	}}}
	original := ToJSONSchemaWithOptions(input, JSONSchemaOptions{Strict: true})
	binding := NewJSONSchemaBinding(original)
	original["additionalProperties"] = true
	schemaMap(t, schemaMap(t, original["properties"])["token"])["format"] = "mutated-after-binding"

	first := binding.JSONSchema()
	ktest.RequireEqual[any](t, first["type"], "object")
	ktest.RequireEqual[any](t, first["additionalProperties"], false)
	token := schemaMap(t, schemaMap(t, first["properties"])["token"])
	ktest.RequireEqual[any](t, token["format"], "password")
	ktest.RequireEqual[any](t, token["writeOnly"], true)
	token["format"] = "mutated-by-caller"

	second := binding.JSONSchema()
	secondToken := schemaMap(t, schemaMap(t, second["properties"])["token"])
	ktest.RequireEqual[any](t, secondToken["format"], "password")
	ktest.RequireEqual[any](t, second["additionalProperties"], false)
}

func TestToJSONSchemaBoundaryPreservesArrayRoots(t *testing.T) {
	t.Parallel()

	input := Schema{Name: "Input", Fields: []Field{{
		Name: "Value", JSONName: "value", Kind: KindString, Required: true,
	}}}
	objectArray := ToJSONSchemaBoundary(&input, true, "", JSONSchemaOptions{Strict: true})
	ktest.RequireEqual[any](t, objectArray["type"], "array")
	item := schemaMap(t, objectArray["items"])
	ktest.RequireEqual[any](t, item["type"], "object")
	ktest.RequireEqual[any](t, item["additionalProperties"], false)

	scalarArray := ToJSONSchemaBoundary(nil, true, "int", JSONSchemaOptions{})
	ktest.RequireEqual[any](t, scalarArray["type"], "array")
	ktest.RequireEqual[any](t, schemaMap(t, scalarArray["items"])["type"], "number")
}

func schemaMap(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected JSON Schema object, got %T", value)
	}
	return result
}
