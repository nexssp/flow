package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func withStrictTypeMode(cfg runner.Config) runner.Config {
	cfg.CompileOpts = append(append([]compiler.CompileOption(nil), cfg.CompileOpts...), compiler.WithStrictTypes())
	return cfg
}

func requireStrictCompileError(t *testing.T, err error, parts ...string) {
	t.Helper()
	ktest.RequireCondition(t, err != nil, "expected a strict compile error")
	for _, part := range parts {
		ktest.RequireErrorContains(t, err, part)
	}
}

func TestStrictTypesRequireTypedPipelineBoundaries(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@pipeline untyped\n  noop\n@end\npipeline.untyped"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-untyped-pipeline.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-untyped-pipeline.nflow")
	requireStrictCompileError(t, err, "strict type mode", "untyped request boundary and an untyped response boundary")
}

func TestStrictTypesAllowTypedPipelineEntrypoint(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.accept"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-valid-entrypoint.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesAllowExplicitDynamicSchemaField(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  payload any\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline accept(request: Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.accept(payload: { anything: 1 })"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-explicit-dynamic.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesRejectUnknownNamedArgumentOnNonStrictPipeline(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema OptionalRequest {\n  name string `default:\"guest\"`\n}\n" +
		"@schema GreetingResponse {\n  name string\n}\n" +
		"@pipeline greet(request: OptionalRequest): GreetingResponse\n  noop\n@end\n" +
		"pipeline.greet(typo: 1)"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-unknown-arg.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-arg.nflow")
	requireStrictCompileError(t, err, "unknown argument(s): typo")
}

func TestStrictTypesRejectMissingNestedRequiredFields(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Nested {\n  id! string\n}\n" +
		"@schema Request {\n  nested! Nested\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline submit(request: !Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.submit(nested: {})"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-nested-required.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-nested-required.nflow")
	requireStrictCompileError(t, err, `field "nested"`, "missing required fields: id")
}

func TestStrictTypesRejectNestedNonLiteralRequiredFields(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Inner {\n  id! string\n}\n" +
		"@schema Request {\n  nested! Inner\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline submit(request: !Request): Response\n  { ok: true }\n@end\n" +
		"{ a: 1 } as obj\n" +
		"-> pipeline.submit(nested: obj)"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-nested-binding.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-nested-binding.nflow")
	requireStrictCompileError(t, err, `field "nested"`, "missing required fields: id")
}

func TestStrictTypesCheckPipelineBodyAgainstResponseSchema(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(request: !Request): !Response\n  { wrong_field: 1 }\n@end\n" +
		"pipeline.bad(id: \"x\")"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-bad-response.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-bad-response.nflow")
	requireStrictCompileError(t, err, "wrong_field", "missing required fields: ok")
	pos, positioned := compiler.PositionOf(err)
	ktest.RequireCondition(t, positioned && pos.Line > 0, "body response error has no source position: %v", err)
}

func TestStrictTypesRejectUnknownPipelineBodyOutput(t *testing.T) {
	unknown := action.New("strict.unknown", func(_ context.Context, value any) (any, error) {
		return value, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "strict-body-output-test",
		Libraries: []action.Library{{Name: "strict", Actions: []action.AnyAction{unknown}}},
	}))
	ktest.RequireNoError(t, err)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(request: !Request): !Response\n  strict.unknown\n@end\n" +
		"pipeline.bad(id: \"x\")"
	_, err = runner.Compile(t.Context(), cfg, source, "strict-unknown-response.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-response.nflow")
	requireStrictCompileError(t, err, "strict type mode requires a statically known value type")
}

func TestStrictTypesAllowExplicitZeroInputPipeline(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema CreateResponse {\n  name! string\n}\n" +
		"@pipeline fixed_response(): !CreateResponse\n  { name: \"created\" }\n@end\n" +
		"pipeline.fixed_response"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-zero-input.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesCheckObjectFormPipelineInput(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Req {\n  id! string\n}\n" +
		"@schema Res {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Req): Res\n  { ok: true }\n@end\n" +
		"{ id: 7 } -> pipeline.accept"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-object-form.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-object-form.nflow")
	requireStrictCompileError(t, err, "contract mismatch")
	pos, positioned := compiler.PositionOf(err)
	ktest.RequireCondition(t, positioned && pos.Line > 0, "object-form error has no source position: %v", err)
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
			_, err := runner.Compile(t.Context(), cfg, source, "strict-object-form-fields.nflow")
			ktest.RequireNoError(t, err)
			_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-object-form-fields.nflow")
			requireStrictCompileError(t, err, tc.want)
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
	ktest.RequireNoError(t, err)
	source := "strict.unknown -> strict.consume"
	_, err = runner.Compile(t.Context(), cfg, source, "strict-unknown-value.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-unknown-value.nflow")
	requireStrictCompileError(t, err, "strict type mode requires a statically known value type")
}

func TestStrictTypesRejectIncompatibleBranches(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := `true ? "text" : 1`
	_, err := runner.Compile(t.Context(), cfg, source, "strict-branches.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-branches.nflow")
	requireStrictCompileError(t, err, "conditional branches have incompatible types")
}

func TestStrictTypeErrorsArePositioned(t *testing.T) {
	cfg := pipelineTestConfig(t)
	for _, tc := range []struct {
		name   string
		source string
		want   string
	}{
		{name: "race", source: `race { "text", 1 }`, want: "race candidates have incompatible types"},
		{name: "on_error", source: `1 ? on_error { else -> "text" }`, want: "on_error branches have incompatible types"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), tc.source, tc.name+".nflow")
			requireStrictCompileError(t, err, tc.want)
			pos, ok := compiler.PositionOf(err)
			ktest.RequireCondition(t, ok && pos.Line > 0, "strict type error has no source position: %v", err)
		})
	}
}

func TestStrictTypesRejectNoopBodyAgainstResponseSchema(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(request: Request): !Response\n  noop\n@end\n" +
		"pipeline.bad(id: \"x\")"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-noop-body.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-noop-body.nflow")
	ktest.RequireErrorContains(t, err, "missing required fields: ok")
	ktest.RequireErrorContains(t, err, "unknown argument(s): id")
}

func TestStrictTypesRejectParallelBodyAgainstResponseSchema(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Response {\n  ok! bool\n}\n" +
		"@pipeline bad(): !Response\n  parallel { wrong: true }\n@end\n" +
		"pipeline.bad"
	_, err := runner.Compile(t.Context(), cfg, source, "strict-parallel-body.nflow")
	ktest.RequireNoError(t, err)
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-parallel-body.nflow")
	ktest.RequireErrorContains(t, err, "missing required fields: ok")
	ktest.RequireErrorContains(t, err, "unknown argument(s): wrong")
}

func TestStrictTypesAllowProjectionSpreadOfSchemaInput(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Request {\n  id! string\n}\n" +
		"@schema Response {\n  id! string\n  ok! bool\n}\n" +
		"@pipeline copy(request: !Request): !Response\n  { ..., ok: true }\n@end\n" +
		"pipeline.copy(id: \"x\")"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-spread-input.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesAllowEmptySliceLiteral(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Item {\n  id! string\n}\n" +
		"@schema Request {\n  items! []Item\n}\n" +
		"@schema Response {\n  ok bool\n}\n" +
		"@pipeline accept(request: !Request): Response\n  { ok: true }\n@end\n" +
		"pipeline.accept(items: [])"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-empty-slice.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesAllowEmptySlicePipelineBody(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Item {\n  id! string\n}\n" +
		"@pipeline empty(): []Item\n  []\n@end\n" +
		"pipeline.empty"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-empty-slice-body.nflow")
	ktest.RequireNoError(t, err)
}

func TestStrictTypesCheckArrayBoundaryElements(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Item {\n  id! string\n}\n" +
		"@pipeline bad(): []Item\n  [{ wrong: 1 }]\n@end\n" +
		"pipeline.bad"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-array-boundary.nflow")
	ktest.RequireErrorContains(t, err, "missing required fields: id")
	ktest.RequireErrorContains(t, err, "unknown argument(s): wrong")
}

func TestStrictTypesPropagateIncludedPipelineContracts(t *testing.T) {
	cfg := pipelineTestConfig(t)
	dir := t.TempDir()
	validChild := "@schema IncludedRequest {\n  id! string\n}\n" +
		"@schema IncludedResponse {\n  ok! bool\n}\n" +
		"@pipeline included(request: !IncludedRequest): !IncludedResponse\n  { ok: true }\n@end\n"
	childPath := filepath.Join(dir, "child.nflow")
	ktest.RequireNoError(t, os.WriteFile(childPath, []byte(validChild), 0o600))
	parentPath := filepath.Join(dir, "main.nflow")
	validParent := "@include \"./child.nflow\" AS child\nchild.pipeline.included(id: \"x\")"
	ktest.RequireNoError(t, os.WriteFile(parentPath, []byte(validParent), 0o600))
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), validParent, parentPath)
	ktest.RequireNoError(t, err)

	untypedChild := "@pipeline included\n  noop\n@end\n"
	ktest.RequireNoError(t, os.WriteFile(childPath, []byte(untypedChild), 0o600))
	_, err = runner.Compile(t.Context(), withStrictTypeMode(cfg), validParent, parentPath)
	ktest.RequireErrorContains(t, err, "strict type mode")
	ktest.RequireErrorContains(t, err, "untyped request boundary and an untyped response boundary")
}

func TestStrictTypesInferOperatorsAndCollectionResults(t *testing.T) {
	cfg := pipelineTestConfig(t)
	source := "@schema Input {\n  items! []int\n  names! []string\n}\n" +
		"@schema Result {\n  doubled! []int\n  picked! []string\n  filtered! []string\n  combined! []string\n  ready! bool\n  label! string\n}\n" +
		"@pipeline transform(req: Input): !Result\n" +
		"  {\n" +
		"    doubled: .items | map(# * 2),\n" +
		"    picked: .names | map(upper(#)),\n" +
		"    filtered: .names | filter(# != \"x\"),\n" +
		"    combined: concat(req.names, [\"tail\"]),\n" +
		"    ready: len(req.names) > 0,\n    label: len(req.names) > 0 ? \"ready\" : \"empty\"\n  }\n" +
		"@end\npipeline.transform"
	_, err := runner.Compile(t.Context(), withStrictTypeMode(cfg), source, "strict-collection-inference.nflow")
	ktest.RequireNoError(t, err)
}
