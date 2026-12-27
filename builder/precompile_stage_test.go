package builder

import (
	"strings"
	"testing"
)

func TestGeneratePrecompiledStageEmitsPortableProgramSource(t *testing.T) {
	const source = `@require runtime
runtime.noop(value: "stage")
`
	compiled := compileCodegenSource(t, source)
	result, err := GeneratePrecompiledStage(PrecompileStageRequest{
		Source:      source,
		SourceName:  "workflows/stage.nflow",
		Compilation: compiled,
	})
	if err != nil {
		t.Fatalf("GeneratePrecompiledStage: %v", err)
	}
	if !strings.Contains(result.ProgramSource, "func buildGeneratedProgram(") {
		t.Fatalf("generated program source missing buildGeneratedProgram")
	}
	if len(result.AtomNames) == 0 {
		t.Fatal("generated program has no atom names")
	}
	if err := checkGeneratedArtifactPaths(result.ProgramSource, "workflows/stage.nflow"); err != nil {
		t.Fatalf("portable artifact check: %v", err)
	}
}

func TestGeneratePrecompiledStageRejectsAbsoluteSourceName(t *testing.T) {
	compiled := compileCodegenSource(t, "@require runtime\nruntime.noop")
	_, err := GeneratePrecompiledStage(PrecompileStageRequest{
		Source:      "@require runtime\nruntime.noop",
		SourceName:  `D:\build\stage.nflow`,
		Compilation: compiled,
	})
	if err == nil || !strings.Contains(err.Error(), "must be portable") {
		t.Fatalf("GeneratePrecompiledStage error = %v, want portable path diagnostic", err)
	}
}
