package codegen

import (
	"errors"
	"fmt"
	"go/format"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/nexssp/flow/compiler"
)

// ModulePlan is the validated action view for one source file in an @include
// graph. Namespace is the full path from the root; the root uses an empty name.
type ModulePlan struct {
	Namespace  string
	SourceName string
	Metadata   map[string]any
	Plan       Plan
}

// ParseGraph validates Go actions in the root and every source module reachable
// through @include, preserving each module's namespace and local declarations.
func ParseGraph(meta map[string]any, sourceName string) ([]ModulePlan, error) {
	modules := make([]ModulePlan, 0)
	byNamespace := make(map[string]int)
	visiting := make(map[*compiler.PreparedSource]bool)
	var visit func(map[string]any, string, string, *compiler.PreparedSource, compiler.Position) error
	visit = func(sourceMeta map[string]any, namespace, name string, prepared *compiler.PreparedSource, importedAt compiler.Position) error {
		if prepared != nil && visiting[prepared] {
			return compiler.SourceError(importedAt, "@include cycle encountered while resolving Go-action source graph")
		}
		if prepared != nil {
			visiting[prepared] = true
			defer delete(visiting, prepared)
		}
		if _, exists := byNamespace[namespace]; exists {
			return compiler.SourceError(importedAt, "duplicate source namespace %q in Go-action graph", namespace)
		}
		plan, err := ParseAndValidateModule(sourceMeta, namespace)
		if err != nil {
			return err
		}
		byNamespace[namespace] = len(modules)
		modules = append(modules, ModulePlan{Namespace: namespace, SourceName: name, Metadata: sourceMeta, Plan: plan})
		for _, imported := range compiler.SourceImports(sourceMeta) {
			if imported.Source == nil {
				return compiler.SourceError(imported.Position, "@include %q has no prepared source metadata for Go-action compilation", imported.Namespace)
			}
			childNamespace := joinNamespace(namespace, imported.Namespace)
			if err := visit(imported.Source.MetadataReadOnly(), childNamespace, imported.Source.SourceName(), imported.Source, imported.Position); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(meta, "", sourceName, nil, compiler.Position{}); err != nil {
		return nil, err
	}
	return modules, nil
}

// GenerateGraph generates one isolated Go package per source module plus a
// root bundle that joins their action libraries. The root package remains
// internal/goactions, while generated module packages are namespaced beneath it.
func GenerateGraph(meta map[string]any, sourceName string) (Generated, error) {
	modules, err := ParseGraph(meta, sourceName)
	if err != nil {
		return Generated{}, err
	}
	if !graphHasActions(modules) {
		return Generated{}, nil
	}
	requiredSchemas, err := requiredGraphSchemas(modules)
	if err != nil {
		return Generated{}, err
	}
	packageDirs := graphPackageDirs(modules, requiredSchemas)
	generated, err := generateGraphModules(modules, packageDirs, requiredSchemas)
	if err != nil {
		return Generated{}, err
	}
	bundleModules := graphBundleModules(modules, packageDirs)
	aggregator, err := generateGraphBundleGlue(bundleModules)
	if err != nil {
		return Generated{}, err
	}
	generated.Files = append(generated.Files, File{Path: path.Join(generatedPackage, "bundle_graph_gen.go"), Content: aggregator})
	return generated, nil
}

func requiredGraphSchemas(modules []ModulePlan) (map[string]map[string]struct{}, error) {
	namespaces := make(map[string]struct{}, len(modules))
	for index := range modules {
		namespaces[modules[index].Namespace] = struct{}{}
	}
	required := make(map[string]map[string]struct{})
	for index := range modules {
		module := &modules[index]
		if len(module.Plan.Actions) == 0 {
			continue
		}
		usedSchemas, err := module.Plan.usedSchemas()
		if err != nil {
			return nil, err
		}
		for _, declared := range usedSchemas {
			owner, localName := schemaOwner(module.Namespace, declared.Name)
			if _, exists := namespaces[owner]; !exists {
				return nil, compiler.SourceError(schemaPosition(declared), "@go action schema %q refers to source namespace %q that is not in the include graph", declared.Name, owner)
			}
			if required[owner] == nil {
				required[owner] = make(map[string]struct{})
			}
			required[owner][localName] = struct{}{}
		}
	}
	return required, nil
}

func graphPackageDirs(modules []ModulePlan, requiredSchemas map[string]map[string]struct{}) map[string]string {
	packageDirs := make(map[string]string, len(modules))
	for index := range modules {
		module := &modules[index]
		if len(module.Plan.Actions) > 0 || len(requiredSchemas[module.Namespace]) > 0 {
			packageDirs[module.Namespace] = modulePackageDir(module.Namespace)
		}
	}
	return packageDirs
}

func generateGraphModules(modules []ModulePlan, packageDirs map[string]string, requiredSchemas map[string]map[string]struct{}) (Generated, error) {
	generated := Generated{}
	for index := range modules {
		module := &modules[index]
		packageDir, needed := packageDirs[module.Namespace]
		if !needed {
			continue
		}
		modulePackages := graphChildPackages(module, packageDirs)
		files, err := generateModule(module.Metadata, module.SourceName, module.Namespace, packageDir, modulePackages, requiredSchemas[module.Namespace])
		if err != nil {
			return Generated{}, err
		}
		generated.Files = append(generated.Files, files.Files...)
		generated.Imports = append(generated.Imports, files.Imports...)
	}
	return generated, nil
}

func graphChildPackages(module *ModulePlan, packageDirs map[string]string) map[string]string {
	modulePackages := make(map[string]string)
	for _, imported := range compiler.SourceImports(module.Metadata) {
		childNamespace := joinNamespace(module.Namespace, imported.Namespace)
		if importedPath, exists := packageDirs[childNamespace]; exists {
			modulePackages[imported.Namespace] = "nflow-harness/" + importedPath
		}
	}
	return modulePackages
}

func graphBundleModules(modules []ModulePlan, packageDirs map[string]string) []generatedModuleImport {
	bundleModules := make([]generatedModuleImport, 0)
	for index := range modules {
		module := &modules[index]
		if len(module.Plan.Actions) == 0 {
			continue
		}
		bundleModules = append(bundleModules, generatedModuleImport{
			Alias: fmt.Sprintf("_flowmodule%d", len(bundleModules)),
			Path:  "nflow-harness/" + packageDirs[module.Namespace],
		})
	}
	return bundleModules
}

func graphHasActions(modules []ModulePlan) bool {
	for index := range modules {
		if len(modules[index].Plan.Actions) > 0 {
			return true
		}
	}
	return false
}

func joinNamespace(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

func schemaOwner(moduleNamespace, schemaName string) (owner, localName string) {
	parent, localName, found := strings.CutLast(schemaName, ".")
	if !found {
		return moduleNamespace, schemaName
	}
	return joinNamespace(moduleNamespace, parent), localName
}

func modulePackageDir(namespace string) string {
	if namespace == "" {
		return path.Join(generatedPackage, "modules", "root")
	}
	parts := strings.Split(namespace, ".")
	for index := range parts {
		parts[index] = "include_" + parts[index]
	}
	return path.Join(append([]string{generatedPackage, "modules"}, parts...)...)
}

func goActionLibraryName(namespace string) string {
	if namespace == "" {
		return "go"
	}
	return namespace + ".go"
}

func qualifiedGoActionName(namespace, action string) string {
	return goActionLibraryName(namespace) + "." + action
}

func generateGraphBundleGlue(modules []generatedModuleImport) (string, error) {
	if len(modules) == 0 {
		return "", errors.New("generate graph Go-action bundle: no action modules")
	}
	sort.Slice(modules, func(i, j int) bool { return modules[i].Alias < modules[j].Alias })
	var source strings.Builder
	source.WriteString("package goactions\n\nimport (\n\tflowcompiler \"github.com/nexssp/flow/compiler\"\n\tkernelaction \"github.com/nexssp/kernel/action\"\n")
	for _, module := range modules {
		fmt.Fprintf(&source, "\t%s %s\n", module.Alias, strconv.Quote(module.Path))
	}
	source.WriteString(")\n\nfunc Bundle() flowcompiler.Bundle {\n\tvar libraries []kernelaction.Library\n")
	for _, module := range modules {
		fmt.Fprintf(&source, "\tlibraries = append(libraries, %s.Bundle().Libraries...)\n", module.Alias)
	}
	source.WriteString("\treturn flowcompiler.Bundle{ID:")
	source.WriteString(strconv.Quote(GeneratedBundleID))
	source.WriteString(", Libraries:libraries}\n}\n\n")
	source.WriteString("func RuntimeBundle() flowcompiler.RuntimeBundle {\n\tbundle := Bundle()\n\treturn flowcompiler.RuntimeBundle{ID:")
	source.WriteString(strconv.Quote(GeneratedBundleID))
	source.WriteString(", Libraries:bundle.Libraries}\n}\n")
	formatted, err := format.Source([]byte(source.String()))
	if err != nil {
		return "", fmt.Errorf("format generated Go-action graph bundle: %w", err)
	}
	return string(formatted), nil
}
