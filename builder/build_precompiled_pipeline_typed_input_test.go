package builder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
	flowtemplate "github.com/nexssp/flow/extensions/template"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestRunBuildPrecompiledScalarSchemaPipelineMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled typed pipeline parity build in short mode")
	}
	assertPrecompiledFixtureParity(t,
		"precompiled_pipeline_scalar_schema_input.nflow",
		`{"value":"memory note"}`,
		map[string]any{"value": "memory note"},
	)
}

func TestRunBuildPrecompiledPointerFloat32PipelineMatchesSourceExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled typed pipeline parity build in short mode")
	}
	assertPrecompiledFixtureParity(t,
		"precompiled_pipeline_pointer_float32_input.nflow",
		`{"score":0.75}`,
		map[string]any{"score": float64(0.75)},
	)
}

func TestPrecompiledPipelineIncompatibleProjectionStillFailsCompilation(t *testing.T) {
	fixturePath := filepath.Join("testdata", "precompiled_pipeline_incompatible_projection.nflow")
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read incompatible projection fixture %q: %v", fixturePath, err)
	}
	config, err := runner.BuildConfig(append(native.Bundles(), flowtemplate.Bundle(nil)))
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	ctx := t.Context()

	_, sourceErr := runner.Compile(ctx, config, string(fixture), fixturePath)
	if sourceErr == nil {
		t.Fatal("source compilation accepted an incompatible field projection")
	}
	for _, want := range []string{"contract mismatch", "template.render", `field "variables"`} {
		if !strings.Contains(sourceErr.Error(), want) {
			t.Fatalf("source compile error = %v, want diagnostic containing %q", sourceErr, want)
		}
	}

	prepared, err := runner.Preflight(ctx, config, string(fixture), fixturePath)
	if err != nil {
		t.Fatalf("preflight incompatible projection fixture: %v", err)
	}
	_, precompiledErr := runner.CompilePreparedForPrecompiledBuild(ctx, config, prepared)
	if precompiledErr == nil {
		t.Fatal("precompiled compilation accepted an incompatible field projection")
	}
	for _, want := range []string{"contract mismatch", "template.render", `field "variables"`} {
		if !strings.Contains(precompiledErr.Error(), want) {
			t.Fatalf("precompiled compile error = %v, want diagnostic containing %q", precompiledErr, want)
		}
	}
}

func TestPrecompiledPipelineImportedSchemaStillLowers(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping precompiled imported schema parity in short mode")
	}
	feature := compiler.SelfTestFeature{
		Source: "main.nflow",
		DSL: `@include ./mid.nflow AS mid
{ value: "imported" } -> mid.pipeline.consume
`,
		Files: map[string]string{
			"main.nflow": `@include ./mid.nflow AS mid
{ value: "imported" } -> mid.pipeline.consume
`,
			"mid.nflow": `@include ./types.nflow AS types

@pipeline consume(request: !types.Input)
  runtime.noop
@end
`,
			"types.nflow": `@schema Input {
  value string
}
`,
		},
	}
	sourcePath, cleanup, err := stagePrecompiledParityFeature(feature)
	if err != nil {
		t.Fatalf("stage imported pipeline schema fixture: %v", err)
	}
	defer cleanup()
	config, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("runner.BuildConfig: %v", err)
	}
	if err := lowerPrecompiledParityFeature(t.Context(), config, feature, sourcePath); err != nil {
		t.Fatalf("precompiled lowering imported pipeline schema: %v", err)
	}
}
