package builder

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nexssp/flow/runner"
)

// PrecompileStageRequest carries a prepared Flow compilation into the
// source-free Go generation stage. It is exported so a Stage 1 build harness
// that resolves external @require bundles can reuse the same lowering pipeline
// as the CLI without duplicating codegen or path scrubbing.
type PrecompileStageRequest struct {
	Source      string
	SourceName  string
	Compilation runner.Compilation
}

// PrecompileStageResult holds the generated Go program source and build
// metadata produced by the precompile stage.
type PrecompileStageResult struct {
	ProgramSource      string
	AtomNames          []string
	Description        string
	NeedsEach          bool
	NeedsGoActions     bool
	NeedsSchemaRuntime bool
	NeedsCLI           bool
}

// GeneratePrecompiledStage lowers a prepared compilation into source-free Go
// program source. SourceName must be portable (a relative source name, not a
// build-machine absolute path); generated artifacts are checked for leaked
// absolute paths before they are returned.
func GeneratePrecompiledStage(req PrecompileStageRequest) (PrecompileStageResult, error) {
	if strings.TrimSpace(req.SourceName) == "" {
		return PrecompileStageResult{}, errors.New("precompile stage: source name is required")
	}
	if isAbsoluteSourcePath(req.SourceName) {
		return PrecompileStageResult{}, fmt.Errorf("precompile stage: source name %q must be portable, not an absolute path", req.SourceName)
	}
	program, err := generateKernelProgram(req.Source, req.Compilation, req.SourceName)
	if err != nil {
		return PrecompileStageResult{}, err
	}
	artifactHash := generatedArtifactHash(program, "", "")
	programSource := generatedProgramSource(program, artifactHash)
	if err := checkGeneratedArtifactPaths(programSource, req.SourceName); err != nil {
		return PrecompileStageResult{}, err
	}
	return PrecompileStageResult{
		ProgramSource:      programSource,
		AtomNames:          append([]string(nil), program.atomNames...),
		Description:        program.description,
		NeedsEach:          program.needsEach,
		NeedsGoActions:     len(program.goActions.Files) != 0,
		NeedsSchemaRuntime: program.needsSchemaRuntime,
		NeedsCLI:           program.cli.needsBinder(),
	}, nil
}

func isAbsoluteSourcePath(name string) bool {
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return true
	}
	if len(name) >= 3 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') {
		return true
	}
	return false
}

func checkGeneratedArtifactPaths(source, sourceName string) error {
	for _, marker := range []string{`LocalPath`, `ModuleRoot`, `SourceModuleRoot`} {
		if strings.Contains(source, marker) {
			return fmt.Errorf("precompile stage: generated source retains build-machine metadata %q; use nflow build --embedded", marker)
		}
	}
	if isAbsoluteSourcePath(sourceName) && strings.Contains(source, sourceName) {
		return fmt.Errorf("precompile stage: generated source retains absolute path %q", sourceName)
	}
	return nil
}
