package runner

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

func TestNewGeneratedPipelineValidatesTypedBoundaries(t *testing.T) {
	t.Parallel()
	inputSchema := schemaruntime.Schema{
		Name: "Input",
		Fields: []schemaruntime.Field{
			{Name: "Name", JSONName: "name", Kind: schemaruntime.KindString, Required: true},
			{Name: "Label", JSONName: "label", Kind: schemaruntime.KindString, HasDefault: true, Default: "computed"},
		},
	}
	outputSchema := schemaruntime.Schema{
		Name: "Output",
		Fields: []schemaruntime.Field{
			{Name: "Name", JSONName: "name", Kind: schemaruntime.KindString, Required: true},
		},
	}
	inner := action.New("test.pipeline_body", func(_ context.Context, payload any) (any, error) {
		values, ok := payload.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("payload = %T, want map[string]any", payload)
		}
		if values["name"] == "bad-response" {
			return map[string]any{"name": 42}, nil
		}
		return map[string]any{"name": values["name"], "label": values["label"]}, nil
	}).Build()
	position := GeneratedPosition{File: "pipeline.nflow", Line: 1, Col: 1}
	pipeline := NewGeneratedPipeline("pipeline.demo", position, inner, GeneratedPipelineOptions{
		InputName:      "request",
		RequestSchema:  &inputSchema,
		RequestStrict:  true,
		ResponseSchema: &outputSchema,
	})

	output, err := action.InvokeAny(t.Context(), pipeline, map[string]any{"name": "Ada"})
	if err != nil {
		t.Fatalf("valid typed pipeline: %v", err)
	}
	values, ok := output.(map[string]any)
	if !ok || values["name"] != "Ada" || values["label"] != "computed" {
		t.Fatalf("typed pipeline output = %#v, want Ada with defaulted label", output)
	}
	if _, err := action.InvokeAny(t.Context(), pipeline, map[string]any{"name": "Ada", "extra": true}); err == nil || !strings.Contains(err.Error(), "unknown fields") {
		t.Fatalf("strict request error = %v, want unknown fields rejection", err)
	}
	if _, err := action.InvokeAny(t.Context(), pipeline, map[string]any{"name": "bad-response"}); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("response schema error = %v, want string type rejection", err)
	}

	arrayInner := action.New("test.array_identity", func(_ context.Context, payload any) (any, error) {
		return payload, nil
	}).Build()
	arrayPipeline := NewGeneratedPipeline("pipeline.words", position, arrayInner, GeneratedPipelineOptions{
		RequestArray:     true,
		RequestItemType:  "string",
		ResponseArray:    true,
		ResponseItemType: "string",
	})
	if _, err := action.InvokeAny(t.Context(), arrayPipeline, []any{"first", "second"}); err != nil {
		t.Fatalf("valid scalar array pipeline: %v", err)
	}
	if _, err := action.InvokeAny(t.Context(), arrayPipeline, []any{"first", 2}); err == nil || !strings.Contains(err.Error(), "request array item [1]") {
		t.Fatalf("scalar request array error = %v, want indexed item rejection", err)
	}
}
