package builder

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

func TestBuildHarnessSourceGraphLoadsExplicitLocalBundleImportsAndNestedRequirements(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "backend")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "go.mod"), "module example.invalid/backend\ngo 1.27.5\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "library.go"), `package nexssflow

import (
	"embed"

	"github.com/nexssp/flow/compiler"
)

//go:embed nflows
var sourceModules embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID: "backend_bundle",
		SourceModules: sourceModules,
		ExportedModules: []string{"nflows/public.nflow"},
	}
}
`)
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "nflows", "public.nflow"), "@include ./private.nflow\npublic.marker\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "nflows", "private.nflow"), "@require example.invalid/nested@v1.2.3\nprivate.marker\n")

	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require example.invalid/backend@v1.0.0 as tenant_auth\n@include tenant_auth:nflows/public.nflow\n")
	requirement := require.Requirement{
		Import:     "example.invalid/backend",
		Version:    "v1.0.0",
		Alias:      "tenant_auth",
		LocalPath:  moduleRoot,
		ModuleRoot: moduleRoot,
	}
	resolved, err := resolveRequirementPackagesWithContext(t.Context(), []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root)
	if err != nil {
		t.Fatalf("resolve local bundle requirement: %v", err)
	}
	bundles, cleanup, err := inspectBundleSourceModules(t.Context(), resolved, mustSelfModuleRoot(t), "", "", root)
	if err != nil {
		t.Fatalf("inspect local bundle source modules: %v", err)
	}
	defer cleanup()
	if got, err := fs.ReadFile(bundles[0].SourceModules, "nflows/public.nflow"); err != nil || !strings.Contains(string(got), "@include ./private.nflow") {
		t.Fatalf("exported module read = %q, %v", got, err)
	}
	preflightSources, err := buildSourcesWithBundleModules(t.Context(), flowPath, bundles)
	if err != nil {
		t.Fatalf("preprocess with loaded bundle sources: %v", err)
	}
	for _, source := range preflightSources {
		for _, imported := range compiler.SourceImports(source.Metadata) {
			if strings.HasPrefix(imported.Source.SourceName(), unavailableBundleSourcePrefix) {
				t.Fatalf("loaded bundle import remained unavailable: %s", imported.Source.SourceName())
			}
		}
	}
	sources, requirements, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err != nil {
		t.Fatalf("build bundle-aware source graph: %v", err)
	}
	if len(sources) != 3 {
		t.Fatalf("preprocessed source count = %d, want root, exported module, and private relative module", len(sources))
	}
	identities := make(map[string]bool)
	for _, source := range sources {
		for _, imported := range compiler.SourceImports(source.Metadata) {
			identities[imported.Source.SourceName()] = true
		}
	}
	for _, want := range []string{
		"bundle://backend_bundle/nflows/public.nflow",
		"bundle://backend_bundle/nflows/private.nflow",
	} {
		if !identities[want] {
			t.Errorf("source graph did not load %q; identities = %v", want, identities)
		}
	}
	foundNested := false
	for _, got := range requirements {
		if got.Import == "example.invalid/nested" && got.Version == "v1.2.3" {
			foundNested = true
			break
		}
	}
	if !foundNested {
		t.Fatalf("nested @require was not returned from imported private source: %+v", requirements)
	}
}

func TestBuildSourcesPreflightSkipsUnavailableBundleModulesWithSourceRoot(t *testing.T) {
	root := t.TempDir()
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require example.invalid/backend@v1.0.0 as tenant_auth\n@include tenant_auth:nflows/public.nflow\n")
	ctx, err := compiler.WithFilesystemSourceRoot(t.Context(), root)
	if err != nil {
		t.Fatalf("set filesystem source root: %v", err)
	}

	sources, err := buildSourcesWithBundleModules(ctx, flowPath, nil)
	if err != nil {
		t.Fatalf("preprocess with unavailable bundle source placeholder: %v", err)
	}
	if len(unavailableBundleSourceReferences(sources)) != 1 {
		t.Fatalf("unavailable source references = %v, want the tenant_auth qualifier", unavailableBundleSourceReferences(sources))
	}
}

func TestBuildHarnessSourceGraphRejectsBundleImportWithoutRequire(t *testing.T) {
	root := t.TempDir()
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@include missing_bundle:nflows/public.nflow\n")

	_, _, err := buildHarnessSourceGraph(t.Context(), []string{flowPath}, nil, mustSelfModuleRoot(t), "", "", root)
	if err == nil || !strings.Contains(err.Error(), "bundle source qualifier \"missing_bundle\" requires a loaded @require bundle") {
		t.Fatalf("missing bundle import error = %v, want the explicit @require diagnostic", err)
	}
	if _, ok := compiler.PositionOf(err); !ok {
		t.Fatalf("missing bundle import error has no source position: %v", err)
	}
}

func TestBuildHarnessSourceGraphMatchesExternalBundleIDWithoutAlias(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "backend")
	writeLocalSourceBundleFixture(t, moduleRoot, "example.invalid/backend", "backend_bundle", "public.marker\n", "private.marker\n")
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./backend\n@include backend_bundle:nflows/public.nflow\n")
	requirement := require.Requirement{Import: "example.invalid/backend", LocalPath: moduleRoot, ModuleRoot: moduleRoot}

	sources, _, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err != nil {
		t.Fatalf("build source graph with bundle-ID qualifier: %v", err)
	}
	if len(sources) != 2 {
		t.Fatalf("source count = %d, want root and exported bundle module", len(sources))
	}
}

func TestBuildHarnessSourceGraphResolvesRelativeLocalRequireFromExportedModule(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "backend")
	writeLocalSourceBundleFixture(t, moduleRoot, "example.invalid/backend", "backend_bundle", "@require ../child as child\npublic.marker\n", "private.marker\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "child", "child.go"), "package child\n")
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./backend as backend\n@include backend:nflows/public.nflow\n")
	requirement := require.Requirement{Import: "example.invalid/backend", Alias: "backend", LocalPath: moduleRoot, ModuleRoot: moduleRoot}

	_, requirements, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err != nil {
		t.Fatalf("build source graph with relative local requirement: %v", err)
	}
	found := false
	for _, got := range requirements {
		if got.Import == "example.invalid/backend/nexssflow/child" && got.LocalPath == filepath.Join(moduleRoot, "nexssflow", "child") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("relative local requirement was not resolved from its exported module: %+v", requirements)
	}
}

func TestBuildHarnessSourceGraphResolvesLooseBundleRelativeRequireAfterInspectorCleanup(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	packageRoot := filepath.Join(root, "backend", "nexssflow")
	writeSourceGraphFixture(t, filepath.Join(packageRoot, "library.go"), `package nexssflow

import (
	"testing/fstest"
	"github.com/nexssp/flow/compiler"
)

func Bundle(_ map[string]string) compiler.Bundle {
	modules := fstest.MapFS{"nflows/public.nflow": &fstest.MapFile{Data: []byte("@require ../child as child\npublic.marker\n")}}
	return compiler.Bundle{ID: "loose_backend", SourceModules: modules, ExportedModules: []string{"nflows/public.nflow"}}
}
`)
	writeSourceGraphFixture(t, filepath.Join(packageRoot, "child", "library.go"), "package child\n")
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./backend as backend\n@include backend:nflows/public.nflow\n")
	requirement, err := require.Parse("./backend as backend", root, nil, flowPath, 1)
	if err != nil {
		t.Fatalf("read loose bundle requirement: %v", err)
	}
	if !requirement.IsLoose {
		t.Fatalf("root requirement = %+v, want a loose package", requirement)
	}

	_, expanded, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err != nil {
		t.Fatalf("build source graph with loose bundle: %v", err)
	}
	wantPath := filepath.Join(packageRoot, "child")
	for _, requirement := range expanded {
		if requirement.IsLocal() && filepath.Clean(requirement.LocalPath) == filepath.Clean(wantPath) {
			return
		}
	}
	t.Fatalf("relative requirement did not resolve from original loose package %q: %+v", wantPath, expanded)
}

func TestBuildHarnessSourceGraphHonorsExternalBundleSourceModuleRoot(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "backend")
	packageDir := filepath.Join(moduleRoot, "nexssflow")
	sourceRoot := filepath.Join(packageDir, "assets")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "go.mod"), "module example.invalid/backend\ngo 1.27.5\n")
	library := `package nexssflow

import (
	"embed"
	"io/fs"

	"github.com/nexssp/flow/compiler"
)

//go:embed assets
var sourceFiles embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	modules, _ := fs.Sub(sourceFiles, "assets")
	return compiler.Bundle{
		ID: "backend_bundle",
		SourceModules: modules,
		ExportedModules: []string{"nflows/public.nflow"},
		SourceModuleRoot: ` + strconv.Quote(filepath.ToSlash(sourceRoot)) + `,
	}
}
`
	writeSourceGraphFixture(t, filepath.Join(packageDir, "library.go"), library)
	writeSourceGraphFixture(t, filepath.Join(sourceRoot, "nflows", "public.nflow"), "@require ../child as child\npublic.marker\n")
	writeSourceGraphFixture(t, filepath.Join(sourceRoot, "child", "library.go"), `package child

import "github.com/nexssp/flow/compiler"

func Bundle(_ map[string]string) compiler.Bundle { return compiler.Bundle{ID: "child_bundle"} }
`)
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./backend as backend\n@include backend:nflows/public.nflow\n")
	requirement := require.Requirement{Import: "example.invalid/backend", Alias: "backend", LocalPath: moduleRoot, ModuleRoot: moduleRoot}

	_, requirements, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err != nil {
		t.Fatalf("build source graph with provider SourceModuleRoot: %v", err)
	}
	wantPath := filepath.Join(sourceRoot, "child")
	found := false
	for _, got := range requirements {
		if got.Import == "example.invalid/backend/nexssflow/assets/child" && got.LocalPath == wantPath {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("relative requirement did not resolve from provider SourceModuleRoot %q: %+v", sourceRoot, requirements)
	}
}

func TestWriteRuntimeBundleConstructionPreservesProviderSourceModuleRoot(t *testing.T) {
	var generated strings.Builder
	writeRuntimeBundleConstruction(&generated, []bundleImport{{
		alias: "backend", path: "example.invalid/backend/nexssflow", target: "example.invalid/backend",
	}})
	code := generated.String()
	if strings.Contains(code, "\t\tb.SourceModuleRoot = sourceModuleRoot\n") {
		t.Fatalf("generated runtime construction overwrites provider root on empty discovery metadata:\n%s", code)
	}
	if !strings.Contains(code, "if sourceModuleRoot != \"\" { b.SourceModuleRoot = sourceModuleRoot }") {
		t.Fatalf("generated runtime construction does not apply discovered roots conditionally:\n%s", code)
	}
}

func TestMaterializeBundleSourceModulesCreatesEmptyDeclaredRoot(t *testing.T) {
	requirements := []require.Requirement{{Import: "example.invalid/empty"}}
	bundles, err := materializeBundleSourceModules(t.TempDir(), requirements, []bundleSourceSnapshot{{
		ID: "empty_bundle", HasSourceModules: true, Modules: map[string][]byte{},
	}})
	if err != nil {
		t.Fatalf("materialize empty source modules: %v", err)
	}
	if len(bundles) != 1 || bundles[0].SourceModules == nil {
		t.Fatalf("materialized bundles = %+v, want a declared source FS", bundles)
	}
	entries, err := fs.ReadDir(bundles[0].SourceModules, ".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("read empty declared source FS = %v, %v; want empty directory", entries, err)
	}
}

func TestBuildHarnessSourceGraphRejectsDuplicateBundleIDsBeforeRelativeInclude(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	for _, name := range []string{"first", "second"} {
		moduleRoot := filepath.Join(root, name)
		writeLocalSourceBundleFixture(t, moduleRoot, "example.invalid/"+name, "shared_bundle", "@include ./private.nflow\n"+name+".marker\n", name+".private\n")
	}
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./first as first\n@require ./second as second\n@include first:nflows/public.nflow AS first_public\n@include second:nflows/public.nflow AS second_public\n")

	_, _, err := buildHarnessSourceGraph(t.Context(), []string{flowPath}, nil, mustSelfModuleRoot(t), "", "", root)
	if err == nil || !strings.Contains(err.Error(), "duplicate bundle ID") {
		t.Fatalf("duplicate bundle IDs error = %v, want rejection before relative include loading", err)
	}
	if _, ok := compiler.PositionOf(err); !ok {
		t.Fatalf("duplicate bundle IDs error has no source position: %v", err)
	}
}

func TestHarnessWithRequirementsCarriesNestedBundleSourceOptionsToRuntime(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration harness test in short mode")
	}
	root := t.TempDir()
	t.Setenv(harnessCacheEnv, filepath.Join(root, "cache"))
	moduleRoot := filepath.Join(root, "backend")
	writeLocalSourceBundleFixture(t, moduleRoot, "example.invalid/backend", "backend_bundle",
		"@require ../child { value: \"nested-option\" }\n@pipeline result\n  {} -> child.get\n@end\n", "private.marker\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "child", "library.go"), `package child

import (
	"context"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

func Bundle(options map[string]string) compiler.Bundle {
	value := options["value"]
	get := action.New("child.get", func(_ context.Context, _ map[string]any) (map[string]any, error) {
		return map[string]any{"value": value}, nil
	}).Build()
	return compiler.Bundle{ID: "child", Libraries: []action.Library{{Name: "child", Actions: []action.AnyAction{get}}}}
}
`)
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require ./backend as backend\n@include backend:nflows/public.nflow AS public\n@assert: result.value == \"nested-option\"\npublic.pipeline.result\n")
	rootRequirements := []require.Requirement{{
		Import:     "example.invalid/backend",
		Alias:      "backend",
		LocalPath:  moduleRoot,
		ModuleRoot: moduleRoot,
		ModulePath: "example.invalid/backend",
	}}
	bin, expandedRequirements, err := EnsureHarnessCLIContextWithRequirements(t.Context(), rootRequirements, flowPath)
	if err != nil {
		t.Fatalf("prepare bundle-aware harness: %v", err)
	}
	foundNestedOption := false
	for _, requirement := range expandedRequirements {
		if requirement.Import == "example.invalid/backend/nexssflow/child" && requirement.Options["value"] == "nested-option" {
			foundNestedOption = true
			break
		}
	}
	if !foundNestedOption {
		t.Fatalf("expanded requirements omit nested child option: %+v", expandedRequirements)
	}
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stdout, stderr bytes.Buffer
	code := RunHarnessWithRequirementsContext(t.Context(), bin, []string{"run", flowPath, "--json"}, expandedRequirements, stdin, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), `"value":"nested-option"`) {
		t.Fatalf("bundle-aware harness returned %d; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestBuildHarnessSourceGraphShutsDownRegisteredSourceBundles(t *testing.T) {
	tests := []struct {
		name       string
		moduleText string
		wantErr    bool
	}{
		{name: "success", moduleText: "public.marker\n"},
		{name: "source inspection error", moduleText: "@include ../missing.nflow\ntrue\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := "builder_source_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
			var shutdowns atomic.Int32
			compiler.Register(id, func(map[string]string) compiler.Bundle {
				return compiler.Bundle{
					ID:              id,
					SourceModules:   fstest.MapFS{"nflows/public.nflow": &fstest.MapFile{Data: []byte(tt.moduleText)}},
					ExportedModules: []string{"nflows/public.nflow"},
					Shutdowns: []compiler.ShutdownFunc{func(context.Context) error {
						shutdowns.Add(1)
						return nil
					}},
				}
			})
			flowPath := filepath.Join(t.TempDir(), "main.nflow")
			writeSourceGraphFixture(t, flowPath, "@require "+id+" v1.0.0\n@include "+id+":nflows/public.nflow\n")

			_, _, _, cleanup, err := buildHarnessSourceGraphWithBundleModules(
				t.Context(), []string{flowPath}, nil, mustSelfModuleRoot(t), "", "", filepath.Dir(flowPath),
			)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected source inspection error")
				}
			} else {
				if err != nil {
					t.Fatalf("build source graph: %v", err)
				}
				if cleanup == nil {
					t.Fatal("successful source graph returned no cleanup function")
				}
				if err := cleanup(); err != nil {
					t.Fatalf("cleanup source graph: %v", err)
				}
			}
			if got := shutdowns.Load(); got != 1 {
				t.Fatalf("registered bundle shutdown calls = %d, want 1", got)
			}
		})
	}
}

func TestBuildHarnessSourceGraphPositionsMissingExternalBundleSources(t *testing.T) {
	skipSlowBuilderTestInShort(t)
	root := t.TempDir()
	moduleRoot := filepath.Join(root, "backend")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "go.mod"), "module example.invalid/backend\ngo 1.27.5\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "library.go"), `package nexssflow

import "github.com/nexssp/flow/compiler"

func Bundle(_ map[string]string) compiler.Bundle { return compiler.Bundle{ID: "backend_bundle"} }
`)
	flowPath := filepath.Join(root, "main.nflow")
	writeSourceGraphFixture(t, flowPath, "@require example.invalid/backend@v1.0.0 as backend\n@include backend:nflows/public.nflow\n")
	requirement := require.Requirement{
		Import:     "example.invalid/backend",
		Version:    "v1.0.0",
		Alias:      "backend",
		LocalPath:  moduleRoot,
		ModuleRoot: moduleRoot,
	}

	_, _, err := buildHarnessSourceGraph(
		t.Context(), []string{flowPath}, []require.Requirement{requirement}, mustSelfModuleRoot(t), "", "", root,
	)
	if err == nil || !strings.Contains(err.Error(), "does not provide exported source modules") {
		t.Fatalf("missing source modules error = %v, want positioned diagnostic", err)
	}
	if _, ok := compiler.PositionOf(err); !ok {
		t.Fatalf("missing source modules error has no source position: %v", err)
	}
}

func TestMergeHarnessRequirementsRejectsConflictingOptions(t *testing.T) {
	first := require.Requirement{Import: "example.invalid/backend", Version: "v1.0.0", Alias: "backend", Options: map[string]string{"mode": "safe"}}
	second := first
	second.Options = map[string]string{"mode": "fast"}

	if _, err := mergeHarnessRequirements([]require.Requirement{first}, []require.Requirement{second}); err == nil || !strings.Contains(err.Error(), "conflicting options") {
		t.Fatalf("conflicting requirement options error = %v, want conflict diagnostic", err)
	}
}

func writeLocalSourceBundleFixture(t *testing.T, moduleRoot, modulePath, bundleID, publicSource, privateSource string) {
	t.Helper()
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "go.mod"), "module "+modulePath+"\ngo 1.27.5\n")
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "library.go"), `package nexssflow

import (
	"embed"

	"github.com/nexssp/flow/compiler"
)

//go:embed nflows
var sourceModules embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{ID: `+`"`+bundleID+`"`+`, SourceModules: sourceModules, ExportedModules: []string{"nflows/public.nflow"}}
}
`)
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "nflows", "public.nflow"), publicSource)
	writeSourceGraphFixture(t, filepath.Join(moduleRoot, "nexssflow", "nflows", "private.nflow"), privateSource)
}
