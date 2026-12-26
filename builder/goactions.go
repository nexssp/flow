package builder

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/nexssp/flow/compiler"
	goactionscodegen "github.com/nexssp/flow/extensions/goactions/codegen"
)

func goActionsForRoot(sources []compiler.BuildSource, rootPath string) (goactionscodegen.Generated, error) {
	absoluteRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return goactionscodegen.Generated{}, fmt.Errorf("resolve Go-action source root: %w", err)
	}
	for _, source := range sources {
		absoluteSource, sourceErr := filepath.Abs(source.File)
		if sourceErr != nil {
			continue
		}
		if filepath.Clean(absoluteSource) != filepath.Clean(absoluteRoot) {
			continue
		}
		generated, generateErr := goactionscodegen.GenerateGraph(source.Metadata, source.File)
		if generateErr != nil {
			return goactionscodegen.Generated{}, generateErr
		}
		return generated, nil
	}
	return goactionscodegen.Generated{}, fmt.Errorf("build source graph: root metadata for %q is missing", rootPath)
}

func validateGoActionImports(generated goactionscodegen.Generated, goMod string) error {
	if len(generated.Imports) == 0 {
		return nil
	}
	parsed, err := modfile.Parse("go.mod", []byte(goMod), nil)
	if err != nil {
		return fmt.Errorf("parse generated build module: %w", err)
	}
	modules := make(map[string]struct{}, len(parsed.Require))
	for _, requirement := range parsed.Require {
		modules[requirement.Mod.Path] = struct{}{}
	}
	for _, imported := range generated.Imports {
		if isStandardGoImport(imported.Path) || importHasModule(imported.Path, modules) {
			continue
		}
		return compiler.SourceError(imported.Position,
			"@go action %q imports %q, but its Go module is not in the generated build module; include it through a resolved @require or another build dependency",
			imported.Action, imported.Path)
	}
	return nil
}

func isStandardGoImport(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

func importHasModule(importPath string, modules map[string]struct{}) bool {
	for modulePath := range modules {
		if importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/") {
			return true
		}
	}
	return false
}
