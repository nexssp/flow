package pipeline_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func withStrictTypeMode(cfg runner.Config) runner.Config {
	cfg.CompileOpts = append(append([]compiler.CompileOption(nil), cfg.CompileOpts...), compiler.WithTypeStrict())
	return cfg
}

func TestStrictTypesRequireTypedPipelineBoundaries(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@pipeline untyped\n  noop\n@end\npipeline.untyped"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-untyped-pipeline.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-untyped-pipeline.nflow")
	if err == nil || !strings.Contains(err.Error(), "strict type mode") ||
		!strings.Contains(err.Error(), "untyped request boundary") {
		t.Fatalf("strict compile error = %v, want untyped request boundary failure", err)
	}
}

func TestStrictTypesAllowTypedPipelineEntrypoint(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.accept"
	if _, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-valid-entrypoint.nflow"); err != nil {
		t.Fatalf("strict compile of typed entrypoint failed: %v", err)
	}
}

func TestStrictTypesAllowExplicitDynamicSchemaField(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  payload any\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline accept(request: Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.accept(payload: { anything: 1 })"
	if _, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-explicit-dynamic.nflow"); err != nil {
		t.Fatalf("strict compile rejected explicit dynamic schema field: %v", err)
	}
}

func TestStrictTypesRejectUnknownNamedArgumentOnNonStrictPipeline(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema OptionalRequest {\n  name string `default:\"guest\"`\n}\n" +
		"@schema GreetingResponse {\n  name string\n}\n" +
		"@pipeline greet(request: OptionalRequest): GreetingResponse\n  noop\n@end\n" +
		"pipeline.greet(typo: 1)"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-unknown-arg.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-arg.nflow")
	if err == nil || !strings.Contains(err.Error(), "unknown argument(s): typo") {
		t.Fatalf("strict compile error = %v, want unknown typo argument failure", err)
	}
}

func TestStrictTypesRejectMissingNestedRequiredFields(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Nested {\n  id! string\n}\n" +
		"@schema Request {\n  nested! Nested\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline submit(request: !Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.submit(nested: {})"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-nested-required.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-nested-required.nflow")
	if err == nil || !strings.Contains(err.Error(), `field "nested"`) ||
		!strings.Contains(err.Error(), "missing required fields: id") {
		t.Fatalf("strict compile error = %v, want nested required-field failure", err)
	}
}

func TestStrictTypesRejectNestedNonLiteralRequiredFields(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Inner {\n  id! string\n}\n" +
		"@schema Request {\n  nested! Inner\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline submit(request: !Request): Response\n  { ok: true }\n@end\n" +
		"{ a: 1 } as obj\n" +
		"-> pipeline.submit(nested: obj)"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-nested-binding.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-nested-binding.nflow")
	if err == nil || !strings.Contains(err.Error(), `field "nested"`) ||
		!strings.Contains(err.Error(), "missing required fields: id") {
		t.Fatalf("strict compile error = %v, want nested non-literal field failure", err)
	}
}

func TestStrictTypesCheckPipelineBodyAgainstResponseSchema(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(request: !Request): !Response\n  { wrong_field: 1 }\n@end\n" +
		"pipeline.bad(id: \"x\")"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-bad-response.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-bad-response.nflow")
	if err == nil || !strings.Contains(err.Error(), "wrong_field") ||
		!strings.Contains(err.Error(), "missing required fields: ok") {
		t.Fatalf("strict compile error = %v, want body response-schema mismatch", err)
	}
}

func TestStrictTypesRejectUnknownPipelineBodyOutput(t *testing.T) {
	unknown := action.New("strict.unknown", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "strict-body-output-test",
		Libraries: []action.Library{{Name: "strict", Actions: []action.AnyAction{unknown}}},
	}))
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(request: !Request): !Response\n  strict.unknown\n@end\n" +
		"pipeline.bad(id: \"x\")"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-unknown-response.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-response.nflow")
	if err == nil || !strings.Contains(err.Error(), "strict type mode requires a statically known value type") {
		t.Fatalf("strict compile error = %v, want unknown body output failure", err)
	}
}

func TestStrictTypesAllowExplicitZeroInputPipeline(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema CreateResponse {\n  name! string\n}\n" +
		"@pipeline fixed_response(): !CreateResponse\n  { name: \"created\" }\n@end\n" +
		"pipeline.fixed_response"
	if _, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-zero-input.nflow"); err != nil {
		t.Fatalf("strict compile rejected explicit zero-input pipeline: %v", err)
	}
}

func TestStrictTypesCheckObjectFormPipelineInput(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Req {\n  id! string\n}\n" +
		"@schema Res {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Req): Res\n  { ok: true }\n@end\n" +
		"{ id: 7 } -> pipeline.accept"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-object-form.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-object-form.nflow")
	if err == nil || !strings.Contains(err.Error(), "contract mismatch") {
		t.Fatalf("strict compile error = %v, want input contract mismatch", err)
	}
}

func TestStrictTypesRejectObjectFormUnknownMissingAndNestedFields(t *testing.T) {
	cfg := pipelineTestConfig(t)
	prefix := "@schema Inner {\n  id! string\n}\n" +
		"@schema Req {\n  id! string\n  nested! Inner\n}\n" +
		"@schema Res {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Req): Res\n  { ok: true }\n@end\n"
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "missing", input: "{ nested: { id: \"x\" } }", want: "missing required fields: id"},
		{name: "unknown", input: "{ id: \"x\", nested: { id: \"y\" }, extra: 1 }", want: "unknown argument(s): extra"},
		{name: "nested missing", input: "{ id: \"x\", nested: {} }", want: `field "nested": missing required fields: id`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := prefix + tc.input + " -> pipeline.accept"
			if _, err := runner.Compile(t.Context(), cfg, source, "strict-object-form-fields.nflow"); err != nil {
				t.Fatalf("default compile failed: %v", err)
			}
			_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-object-form-fields.nflow")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("strict compile error = %v, want %q", err, tc.want)
			}
		})
	}
}

type strictTypeRequest struct {
	ID string `json:"id"`
}

type strictTypeResponse struct {
	OK bool `json:"ok"`
}

func TestStrictTypesRejectUnknownIntermediateValue(t *testing.T) {
	unknown := action.New("strict.unknown", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	consume := action.New("strict.consume", func(_ context.Context, request strictTypeRequest) (strictTypeResponse, error) {
		return strictTypeResponse{OK: request.ID != ""}, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "strict-types-test",
		Libraries: []action.Library{{Name: "strict", Actions: []action.AnyAction{unknown, consume}}},
	}))
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	source := "strict.unknown -> strict.consume"
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-unknown-value.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-value.nflow")
	if err == nil || !strings.Contains(err.Error(), "strict type mode requires a statically known value type") {
		t.Fatalf("strict compile error = %v, want unknown intermediate value failure", err)
	}
}

func TestStrictTypesRejectIncompatibleBranches(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := `true ? "text" : 1`
	if _, err := runner.Compile(t.Context(), cfg, source, "strict-branches.nflow"); err != nil {
		t.Fatalf("default compile failed: %v", err)
	}
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-branches.nflow")
	if err == nil || !strings.Contains(err.Error(), "conditional branches have incompatible types") {
		t.Fatalf("strict compile error = %v, want incompatible-branch failure", err)
	}
}
