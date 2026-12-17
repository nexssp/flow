package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/flow/runner"
)

const unavailableBundleSourcePrefix = "bundle://unavailable/"

type bundleSourceReference struct {
	qualifier string
	position  compiler.Position
	source    string
}

type bundleSourceSnapshot struct {
	ID               string            `json:"id"`
	Alias            string            `json:"alias"`
	HasSourceModules bool              `json:"has_source_modules"`
	ExportedModules  []string          `json:"exported_modules"`
	Modules          map[string][]byte `json:"modules"`
	SourceModuleRoot string            `json:"source_module_root,omitempty"`
}

// buildHarnessSourceGraph resolves exported source modules only when preprocessing
// encounters an explicit bundle-qualified @include. The normal preflight loader
// keeps the filesystem fallback and exposes unresolved imports for validation.
func buildHarnessSourceGraph(
	ctx context.Context,
	paths []string,
	requirements []require.Requirement,
	driverRoot, driverVersion, goworkPath, sourceDir string,
) ([]compiler.BuildSource, []require.Requirement, error) {
	sources, allRequirements, _, cleanup, err := buildHarnessSourceGraphWithBundleModules(ctx, paths, requirements, driverRoot, driverVersion, goworkPath, sourceDir)
	if cleanup != nil {
		if cleanupErr := cleanup(); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("harness: source graph cleanup: %w", cleanupErr))
		}
	}
	return sources, allRequirements, err
}

// DiscoverHarnessSourceGraphContext preprocesses one source file and its explicit
// bundle-source imports, returning the complete source graph and discovered
// requirements. preloadedBundles are borrowed for this call; their lifecycle
// remains owned by the caller.
func DiscoverHarnessSourceGraphContext(ctx context.Context, path string, requirements []require.Requirement, preloadedBundles []compiler.Bundle, directives *compiler.DirectiveTable) ([]compiler.BuildSource, []require.Requirement, error) {
	if ctx == nil {
		return nil, nil, errors.New("harness: nil source graph context")
	}
	if path == "" {
		return nil, nil, errors.New("harness: missing source path")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	sourceDir := filepath.Dir(absolutePath)
	driverRoot, driverVersion := resolveDriverInfoForSource(sourceDir)
	if validationErr := validateDriverInfo(driverRoot, driverVersion); validationErr != nil {
		return nil, nil, validationErr
	}
	sources, allRequirements, _, cleanup, err := buildHarnessSourceGraphWithInitialBundles(
		ctx, []string{absolutePath}, requirements, preloadedBundles, directives,
		driverRoot, driverVersion, findGoWork(sourceDir), sourceDir,
	)
	if cleanup != nil {
		if cleanupErr := cleanup(); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("harness: source graph cleanup: %w", cleanupErr))
		}
	}
	return sources, allRequirements, err
}

func buildHarnessSourceGraphWithBundleModules(
	ctx context.Context,
	paths []string,
	requirements []require.Requirement,
	driverRoot, driverVersion, goworkPath, sourceDir string,
) (sources []compiler.BuildSource, allRequirements []require.Requirement, loadedBundles []compiler.Bundle, cleanupFn func() error, err error) {
	return buildHarnessSourceGraphWithInitialBundles(ctx, paths, requirements, nil, nil, driverRoot, driverVersion, goworkPath, sourceDir)
}

func validateInitialSourceBundleIDs(ctx context.Context, paths []string, requirements []require.Requirement, bundles []compiler.Bundle, directives *compiler.DirectiveTable) error {
	if len(bundles) <= 1 {
		return nil
	}
	_, _, references, err := discoverHarnessSourceGraph(ctx, paths, requirements, nil, nil, directives)
	if err != nil {
		return err
	}
	return duplicateSourceBundleIDError(bundles, nil, references)
}

func buildHarnessSourceGraphWithInitialBundles(
	ctx context.Context,
	paths []string,
	requirements []require.Requirement,
	initialBundles []compiler.Bundle,
	directives *compiler.DirectiveTable,
	driverRoot, driverVersion, goworkPath, sourceDir string,
) (sources []compiler.BuildSource, allRequirements []require.Requirement, loadedBundles []compiler.Bundle, cleanupFn func() error, err error) {
	if validationErr := validateInitialSourceBundleIDs(ctx, paths, requirements, initialBundles, directives); validationErr != nil {
		return nil, nil, nil, nil, validationErr
	}
	bundles := append([]compiler.Bundle(nil), initialBundles...)
	cleanups := make([]func() error, 0)
	bundleHost := runner.NewHost()
	registeredInstances := make(map[string]compiler.Bundle)
	cleanup := func() error {
		var cleanupErr error
		for i := range slices.Backward(cleanups) {
			cleanupErr = errors.Join(cleanupErr, cleanups[i]())
		}
		return errors.Join(cleanupErr, bundleHost.Shutdown(ctx))
	}
	cleanupOnReturn := true
	defer func() {
		if cleanupOnReturn {
			if cleanupErr := cleanup(); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("harness: source graph cleanup: %w", cleanupErr))
			}
		}
	}()
	resolvedSources := []require.Requirement(nil)
	attemptedQualifiers := make(map[string]bool)

	for {
		var references []bundleSourceReference
		sources, allRequirements, references, err = discoverSourceGraphIteration(
			ctx, paths, requirements, bundles, resolvedSources, directives, attemptedQualifiers,
		)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		registered, registeredQualifiers, err := registeredSourceBundlesForReferences(allRequirements, references, bundleHost, registeredInstances)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		var added bool
		bundles, added, err = appendNewSourceBundles(bundles, registered, references)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if added {
			for _, qualifier := range registeredQualifiers {
				attemptedQualifiers[qualifier] = true
			}
			continue
		}

		if len(references) == 0 {
			cleanupOnReturn = false
			return sources, allRequirements, bundles, cleanup, nil
		}

		candidates, err := sourceRequirementsForReferences(allRequirements, references)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		resolved, err := resolveRequirementPackagesWithContext(ctx, candidates, driverRoot, driverVersion, goworkPath, sourceDir)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		loaded, cleanup, err := inspectBundleSourceModules(ctx, resolved, driverRoot, driverVersion, goworkPath, sourceDir)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		cleanups = append(cleanups, cleanup)
		if validationErr := validateResolvedSourceReferences(references, resolved, loaded); validationErr != nil {
			return nil, nil, nil, nil, validationErr
		}
		resolvedSources, err = mergeHarnessRequirements(resolvedSources, resolved)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		bundles, _, err = appendNewSourceBundles(bundles, loaded, references)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, reference := range references {
			attemptedQualifiers[reference.qualifier] = true
		}
	}
}

func discoverSourceGraphIteration(
	ctx context.Context,
	paths []string,
	requirements []require.Requirement,
	bundles []compiler.Bundle,
	resolvedSources []require.Requirement,
	directives *compiler.DirectiveTable,
	attemptedQualifiers map[string]bool,
) ([]compiler.BuildSource, []require.Requirement, []bundleSourceReference, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	sources, allRequirements, references, err := discoverHarnessSourceGraph(ctx, paths, requirements, bundles, resolvedSources, directives)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := validateUnresolvedSourceReferences(references, attemptedQualifiers, bundles); err != nil {
		return nil, nil, nil, err
	}
	return sources, allRequirements, references, nil
}

func discoverHarnessSourceGraph(
	ctx context.Context,
	paths []string,
	requirements []require.Requirement,
	bundles []compiler.Bundle,
	resolvedSources []require.Requirement,
	directives *compiler.DirectiveTable,
) ([]compiler.BuildSource, []require.Requirement, []bundleSourceReference, error) {
	var sources []compiler.BuildSource
	for _, path := range paths {
		fragments, err := buildSourcesWithBundleModulesAndDirectives(ctx, path, bundles, directives)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("harness: inspect source %s: %w", path, err)
		}
		sources = append(sources, fragments...)
	}
	discovered, err := requirementsFromBuildSources(sources)
	if err != nil {
		return nil, nil, nil, err
	}
	allRequirements, err := mergeHarnessRequirements(requirements, discovered)
	if err != nil {
		return nil, nil, nil, err
	}
	allRequirements = mergeResolvedHarnessRequirements(allRequirements, resolvedSources)
	return sources, allRequirements, unavailableBundleSourceReferences(sources), nil
}

func validateUnresolvedSourceReferences(references []bundleSourceReference, attempted map[string]bool, bundles []compiler.Bundle) error {
	for _, reference := range references {
		if !attempted[reference.qualifier] {
			continue
		}
		loaded := make([]string, 0, len(bundles))
		for i := range bundles {
			loaded = append(loaded, bundles[i].ID+" as "+bundles[i].Alias)
		}
		return compiler.SourceError(reference.position,
			"bundle source qualifier %q remained unavailable after its @require bundle was loaded (source %q; loaded bundles %v)",
			reference.qualifier, reference.source, loaded)
	}
	return nil
}

func sourceRequirementsForReferences(requirements []require.Requirement, references []bundleSourceReference) ([]require.Requirement, error) {
	candidates := make([]require.Requirement, 0, len(references))
	for _, reference := range references {
		matches := requirementsForSourceQualifier(requirements, reference.qualifier)
		switch len(matches) {
		case 0:
			foundExternal := false
			for i := range requirements {
				requirement := requirements[i]
				if require.IsRegisteredInProcessRequirement(requirement) {
					continue
				}
				foundExternal = true
				candidates = appendUniqueHarnessRequirement(candidates, requirement)
			}
			if !foundExternal {
				return nil, compiler.SourceError(reference.position,
					"bundle source qualifier %q requires a loaded @require bundle", reference.qualifier)
			}
		case 1:
			if require.IsRegisteredInProcessRequirement(matches[0]) {
				return nil, compiler.SourceError(reference.position,
					"bundle %q does not provide exported source modules for qualifier %q", matches[0].Import, reference.qualifier)
			}
			candidates = appendUniqueHarnessRequirement(candidates, matches[0])
		default:
			return nil, compiler.SourceError(reference.position,
				"bundle source qualifier %q is ambiguous across @require declarations", reference.qualifier)
		}
	}
	return candidates, nil
}

func validateResolvedSourceReferences(references []bundleSourceReference, requirements []require.Requirement, bundles []compiler.Bundle) error {
	for _, reference := range references {
		matchedBundle := false
		providesSource := false
		matchedImport := ""
		loaded := make([]string, 0, len(bundles))
		for i := range requirements {
			bundle := bundles[i]
			loaded = append(loaded, bundle.ID+" as "+bundle.Alias)
			idMatches := bundle.ID == reference.qualifier && compiler.IsValidNamespaceQualifier(bundle.ID)
			if !idMatches && bundle.Alias != reference.qualifier {
				continue
			}
			matchedBundle = true
			matchedImport = requirements[i].Import
			if bundle.SourceModules != nil {
				providesSource = true
			}
		}
		if providesSource {
			continue
		}
		if matchedBundle {
			return compiler.SourceError(reference.position,
				"@require %q resolves to bundle qualifier %q, but does not provide exported source modules",
				matchedImport, reference.qualifier)
		}
		if !matchedBundle {
			return compiler.SourceError(reference.position,
				"bundle source qualifier %q does not match any required bundle ID or alias (loaded bundles %v)", reference.qualifier, loaded)
		}
	}
	return nil
}

func requirementsFromBuildSources(sources []compiler.BuildSource) ([]require.Requirement, error) {
	var requirements []require.Requirement
	for _, source := range sources {
		found, err := require.FromMeta(source.Metadata)
		if err != nil {
			return nil, err
		}
		requirements, err = mergeHarnessRequirements(requirements, found)
		if err != nil {
			return nil, err
		}
	}
	return requirements, nil
}

func mergeHarnessRequirements(existing, additions []require.Requirement) ([]require.Requirement, error) {
	merged := make([]require.Requirement, 0, len(existing)+len(additions))
	indexes := make(map[string]int, len(merged)+len(additions))
	add := func(requirement require.Requirement) error {
		key := harnessRequirementKey(requirement)
		if index, exists := indexes[key]; exists {
			if !maps.Equal(merged[index].Options, requirement.Options) {
				return fmt.Errorf("@require: duplicate declaration for %q (version %q, alias %q) has conflicting options", requirement.Import, requirement.Version, requirement.Alias)
			}
			return nil
		}
		indexes[key] = len(merged)
		merged = append(merged, requirement)
		return nil
	}
	for _, group := range [][]require.Requirement{existing, additions} {
		for i := range group {
			requirement := group[i]
			if err := add(requirement); err != nil {
				return nil, err
			}
		}
	}
	return merged, nil
}

func mergeResolvedHarnessRequirements(requirements, resolved []require.Requirement) []require.Requirement {
	byKey := make(map[string]require.Requirement, len(resolved))
	for i := range resolved {
		requirement := resolved[i]
		byKey[harnessRequirementKey(requirement)] = requirement
	}
	merged := append([]require.Requirement(nil), requirements...)
	for i := range merged {
		requirement := merged[i]
		if result, exists := byKey[harnessRequirementKey(requirement)]; exists {
			merged[i] = result
		}
	}
	return merged
}

func appendUniqueHarnessRequirement(requirements []require.Requirement, candidate require.Requirement) []require.Requirement {
	key := harnessRequirementKey(candidate)
	for i := range requirements {
		requirement := requirements[i]
		if harnessRequirementKey(requirement) == key {
			return requirements
		}
	}
	return append(requirements, candidate)
}

func harnessRequirementKey(requirement require.Requirement) string {
	return requirement.Import + "\x00" + requirement.Version + "\x00" + requirement.Alias
}

func registeredSourceBundlesForReferences(requirements []require.Requirement, references []bundleSourceReference, host *runner.Host, instances map[string]compiler.Bundle) (bundles []compiler.Bundle, qualifiers []string, err error) {
	for _, reference := range references {
		matches := requirementsForSourceQualifier(requirements, reference.qualifier)
		var candidates []require.Requirement
		switch len(matches) {
		case 0:
			for i := range requirements {
				requirement := requirements[i]
				if require.IsRegisteredInProcessRequirement(requirement) {
					candidates = appendUniqueHarnessRequirement(candidates, requirement)
				}
			}
		case 1:
			if require.IsRegisteredInProcessRequirement(matches[0]) {
				candidates = append(candidates, matches[0])
			}
		default:
			continue
		}
		for i := range candidates {
			requirement := candidates[i]
			key := harnessRequirementKey(requirement)
			bundle, exists := instances[key]
			if !exists {
				factory, ok := compiler.Lookup(requirement.Import)
				if !ok {
					factory, ok = compiler.Lookup(require.NormalizeID(requirement.Import))
				}
				if !ok {
					continue
				}
				bundle = factory(requirement.Options)
				if err := host.Own(bundle); err != nil {
					return nil, nil, err
				}
				if requirement.Alias != "" {
					bundle.Alias = requirement.Alias
				}
				instances[key] = bundle
			}
			idMatches := bundle.ID == reference.qualifier && compiler.IsValidNamespaceQualifier(bundle.ID)
			if !idMatches && bundle.Alias != reference.qualifier {
				continue
			}
			if bundle.SourceModules == nil {
				return nil, nil, compiler.SourceError(reference.position,
					"bundle %q does not provide exported source modules for qualifier %q", requirement.Import, reference.qualifier)
			}
			bundles = append(bundles, bundle)
			qualifiers = append(qualifiers, reference.qualifier)
		}
	}
	return bundles, qualifiers, nil
}

func appendNewSourceBundles(existing, additions []compiler.Bundle, references []bundleSourceReference) ([]compiler.Bundle, bool, error) {
	if err := duplicateSourceBundleIDError(existing, additions, references); err != nil {
		return nil, false, err
	}
	seen := make(map[string]struct{}, len(existing))
	for i := range existing {
		seen[existing[i].ID+"\x00"+existing[i].Alias] = struct{}{}
	}
	added := false
	for i := range additions {
		bundle := additions[i]
		key := bundle.ID + "\x00" + bundle.Alias
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		existing = append(existing, bundle)
		added = true
	}
	return existing, added, nil
}

func duplicateSourceBundleIDError(existing, additions []compiler.Bundle, references []bundleSourceReference) error {
	bundles := append(append([]compiler.Bundle(nil), existing...), additions...)
	byID := make(map[string]*compiler.Bundle, len(bundles))
	for i := range bundles {
		bundle := &bundles[i]
		if bundle.SourceModules == nil {
			continue
		}
		previous, exists := byID[bundle.ID]
		if !exists {
			byID[bundle.ID] = bundle
			continue
		}
		if previous.Alias == bundle.Alias {
			continue
		}
		for _, reference := range references {
			if reference.qualifier == previous.Alias || reference.qualifier == bundle.Alias || reference.qualifier == bundle.ID {
				return compiler.SourceError(reference.position,
					"duplicate bundle ID %q has source aliases %q and %q", bundle.ID, previous.Alias, bundle.Alias)
			}
		}
		return fmt.Errorf("harness: duplicate source bundle ID %q has aliases %q and %q", bundle.ID, previous.Alias, bundle.Alias)
	}
	return nil
}

func unavailableBundleSourceReferences(sources []compiler.BuildSource) []bundleSourceReference {
	var references []bundleSourceReference
	seen := make(map[string]struct{})
	for _, source := range sources {
		for _, imported := range compiler.SourceImports(source.Metadata) {
			name := imported.Source.SourceName()
			if !strings.HasPrefix(name, unavailableBundleSourcePrefix) {
				continue
			}
			rest := strings.TrimPrefix(name, unavailableBundleSourcePrefix)
			qualifier, _, ok := strings.Cut(rest, "/")
			if !ok || qualifier == "" {
				continue
			}
			if _, exists := seen[qualifier]; exists {
				continue
			}
			seen[qualifier] = struct{}{}
			references = append(references, bundleSourceReference{qualifier: qualifier, position: imported.Position, source: name})
		}
	}
	return references
}

func requirementsForSourceQualifier(requirements []require.Requirement, qualifier string) []require.Requirement {
	var matches []require.Requirement
	for i := range requirements {
		requirement := requirements[i]
		if requirementMatchesSourceQualifier(requirement, qualifier) {
			matches = appendUniqueHarnessRequirement(matches, requirement)
		}
	}
	return matches
}

func requirementMatchesSourceQualifier(requirement require.Requirement, qualifier string) bool {
	return requirement.Alias == qualifier || requirement.Import == qualifier || require.NormalizeID(requirement.Import) == qualifier
}

func inspectBundleSourceModules(
	ctx context.Context,
	requirements []require.Requirement,
	driverRoot, driverVersion, goworkPath, sourceDir string,
) (bundles []compiler.Bundle, cleanupFn func() error, err error) {
	moduleRoot, err := os.MkdirTemp("", "nflow-bundle-source-modules-")
	if err != nil {
		return nil, nil, fmt.Errorf("harness: source module temp dir: %w", err)
	}
	cleanupModules := func() error { return os.RemoveAll(moduleRoot) }
	cleanupOnError := true
	defer func() {
		if cleanupOnError || err != nil {
			if cleanupErr := cleanupModules(); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("harness: source module cleanup: %w", cleanupErr))
			}
		}
	}()

	inspectorDir, err := os.MkdirTemp("", "nflow-bundle-source-inspector-")
	if err != nil {
		return nil, nil, fmt.Errorf("harness: source inspector temp dir: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(inspectorDir); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("harness: source inspector cleanup: %w", cleanupErr))
		}
	}()

	imports, err := prepareBundleImports(inspectorDir, requirements)
	if err != nil {
		return nil, nil, err
	}
	snapshots, err := inspectBundleSourceSnapshots(ctx, inspectorDir, requirements, imports, driverRoot, driverVersion, goworkPath, sourceDir)
	if err != nil {
		return nil, nil, err
	}
	if len(snapshots) != len(requirements) {
		return nil, nil, fmt.Errorf("harness: source inspector returned %d bundles, want %d", len(snapshots), len(requirements))
	}
	if len(imports) != len(snapshots) {
		return nil, nil, fmt.Errorf("harness: source inspector prepared %d imports, want %d", len(imports), len(snapshots))
	}
	var sourceImports []bundleImport
	var sourceIndices []int
	for i := range snapshots {
		if snapshots[i].HasSourceModules {
			sourceImports = append(sourceImports, imports[i])
			sourceIndices = append(sourceIndices, i)
		}
	}
	if len(sourceImports) > 0 {
		var packageRoots map[string]string
		packageRoots, err = bundleSourcePackageRoots(ctx, inspectorDir, sourceImports)
		if err != nil {
			return nil, nil, err
		}
		for i, imported := range sourceImports {
			index := sourceIndices[i]
			var root string
			var rootErr error
			if requirements[index].IsLoose {
				root, rootErr = resolveLooseBundleSourceModuleRoot(
					imported.path, inspectorDir, packageRoots[imported.path],
					loosePackageSourceDir(requirements[index]), snapshots[index].SourceModuleRoot,
				)
			} else {
				root, rootErr = resolveBundleSourceModuleRoot(
					imported.path, packageRoots[imported.path], snapshots[index].SourceModuleRoot,
				)
			}
			if rootErr != nil {
				return nil, nil, rootErr
			}
			snapshots[index].SourceModuleRoot = root
			requirements[index].SourceModuleRoot = root
		}
	}

	bundles, err = materializeBundleSourceModules(moduleRoot, requirements, snapshots)
	if err != nil {
		return nil, nil, err
	}
	cleanupOnError = false
	return bundles, cleanupModules, nil
}

func resolveBundleSourceModuleRoot(importPath, packageRoot, sourceModuleRoot string) (string, error) {
	if packageRoot == "" {
		return "", fmt.Errorf("harness: source inspector did not resolve package directory for %q", importPath)
	}
	root := sourceModuleRoot
	if root == "" {
		root = packageRoot
	} else if !filepath.IsAbs(root) {
		root = filepath.Join(packageRoot, root)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("harness: resolve source module root for %q: %w", importPath, err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("harness: source module root for %q: %w", importPath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("harness: source module root for %q: %q is not a directory", importPath, root)
	}
	return root, nil
}

func resolveLooseBundleSourceModuleRoot(importPath, inspectorDir, packageRoot, originalRoot, sourceModuleRoot string) (string, error) {
	if originalRoot == "" {
		return "", fmt.Errorf("harness: source inspector did not resolve original loose package directory for %q", importPath)
	}
	root := sourceModuleRoot
	switch {
	case root == "":
		root = originalRoot
	case !filepath.IsAbs(root):
		root = filepath.Join(originalRoot, root)
	default:
		stagedRoot, err := filepath.Abs(root)
		if err != nil {
			return "", fmt.Errorf("harness: resolve staged source module root for %q: %w", importPath, err)
		}
		stagedInspector, err := filepath.Abs(inspectorDir)
		if err != nil {
			return "", fmt.Errorf("harness: resolve source inspector directory for %q: %w", importPath, err)
		}
		withinInspector, err := filepath.Rel(stagedInspector, stagedRoot)
		if err != nil {
			return "", fmt.Errorf("harness: compare staged source module root for %q: %w", importPath, err)
		}
		if withinInspector != ".." && !strings.HasPrefix(withinInspector, ".."+string(filepath.Separator)) {
			packageRoot, err = filepath.Abs(packageRoot)
			if err != nil {
				return "", fmt.Errorf("harness: resolve staged package root for %q: %w", importPath, err)
			}
			packageRelative, err := filepath.Rel(packageRoot, stagedRoot)
			if err != nil {
				return "", fmt.Errorf("harness: resolve staged source module path for %q: %w", importPath, err)
			}
			root = filepath.Join(originalRoot, packageRelative)
		}
	}
	return resolveBundleSourceModuleRoot(importPath, originalRoot, root)
}

func inspectBundleSourceSnapshots(
	ctx context.Context,
	inspectorDir string,
	requirements []require.Requirement,
	imports []bundleImport,
	driverRoot, driverVersion, goworkPath, sourceDir string,
) ([]bundleSourceSnapshot, error) {
	goMod := harnessGoMod(driverRoot, driverVersion, goworkPath, requirements, sourceDir)
	if err := os.WriteFile(filepath.Join(inspectorDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		return nil, fmt.Errorf("harness: write source inspector go.mod: %w", err)
	}
	mainSource, err := bundleSourceInspectorMain(imports)
	if err != nil {
		return nil, err
	}
	if writeErr := os.WriteFile(filepath.Join(inspectorDir, "main.go"), mainSource, 0o600); writeErr != nil {
		return nil, fmt.Errorf("harness: write source inspector: %w", writeErr)
	}
	outputPath := filepath.Join(inspectorDir, "sources.json")
	if runErr := runGoContext(ctx, inspectorDir, "run", "-mod=mod", ".", outputPath); runErr != nil {
		return nil, fmt.Errorf("harness: inspect required bundle source modules: %w", runErr)
	}
	data, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, fmt.Errorf("harness: read inspected bundle source modules: %w", err)
	}
	var snapshots []bundleSourceSnapshot
	if err := json.Unmarshal(data, &snapshots); err != nil {
		return nil, fmt.Errorf("harness: decode inspected bundle source modules: %w", err)
	}
	return snapshots, nil
}

func bundleSourcePackageRoots(ctx context.Context, directory string, imports []bundleImport) (map[string]string, error) {
	args := []string{"list", "-mod=mod", "-json"}
	for _, imported := range imports {
		args = append(args, imported.path)
	}
	output, err := runGoOutputContext(ctx, directory, args...)
	if err != nil {
		return nil, fmt.Errorf("harness: resolve required bundle source package directories: %w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	packageRoots := make(map[string]string, len(imports))
	for {
		var pkg struct {
			ImportPath string `json:"ImportPath"`
			Dir        string `json:"Dir"`
		}
		if err := decoder.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("harness: decode required bundle package directories: %w", err)
		}
		if pkg.ImportPath == "" || pkg.Dir == "" {
			return nil, errors.New("harness: Go returned an empty required bundle import path or package directory")
		}
		packageRoots[pkg.ImportPath] = pkg.Dir
	}
	for _, imported := range imports {
		if packageRoots[imported.path] == "" {
			return nil, fmt.Errorf("harness: Go did not return a package directory for %q", imported.path)
		}
	}
	return packageRoots, nil
}

func materializeBundleSourceModules(moduleRoot string, requirements []require.Requirement, snapshots []bundleSourceSnapshot) ([]compiler.Bundle, error) {
	if len(requirements) != len(snapshots) {
		return nil, fmt.Errorf("harness: source inspector returned %d bundles, want %d", len(snapshots), len(requirements))
	}
	bundles := make([]compiler.Bundle, 0, len(snapshots))
	for i, snapshot := range snapshots {
		if i >= len(requirements) {
			return nil, fmt.Errorf("harness: source inspector returned an unmatched bundle at index %d", i)
		}
		requirement := requirements[i]
		if snapshot.ID == "" {
			return nil, fmt.Errorf("@require %s: bundle source inspector returned an empty bundle ID", requirement.Import)
		}
		if !snapshot.HasSourceModules {
			bundles = append(bundles, compiler.Bundle{ID: snapshot.ID, Alias: snapshot.Alias})
			continue
		}
		bundleDir := filepath.Join(moduleRoot, fmt.Sprintf("bundle-%d", i))
		if err := os.MkdirAll(bundleDir, 0o700); err != nil {
			return nil, fmt.Errorf("harness: create bundle source root: %w", err)
		}
		for name, contents := range snapshot.Modules {
			if name == "." || !fs.ValidPath(name) || strings.Contains(name, `\`) || !filepath.IsLocal(filepath.FromSlash(name)) {
				return nil, fmt.Errorf("@require %s: bundle source inspector returned invalid module path %q", requirement.Import, name)
			}
			destination := filepath.Join(bundleDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
				return nil, fmt.Errorf("harness: create bundle source directory: %w", err)
			}
			if err := os.WriteFile(destination, contents, 0o600); err != nil {
				return nil, fmt.Errorf("harness: write bundle source module: %w", err)
			}
		}
		bundles = append(bundles, compiler.Bundle{
			ID:               snapshot.ID,
			Alias:            snapshot.Alias,
			SourceModules:    os.DirFS(bundleDir),
			ExportedModules:  snapshot.ExportedModules,
			SourceModuleRoot: snapshot.SourceModuleRoot,
		})
	}
	return bundles, nil
}

func bundleSourceInspectorMain(imports []bundleImport) ([]byte, error) {
	var source strings.Builder
	source.WriteString("package main\n\nimport (\n")
	source.WriteString("\t\"encoding/json\"\n\t\"fmt\"\n\t\"io/fs\"\n\t\"os\"\n\t\"reflect\"\n")
	source.WriteString("\tflowcompiler \"github.com/nexssp/flow/compiler\"\n")
	writeBundleImports(&source, imports)
	source.WriteString(")\n\ntype snapshot struct {\n")
	source.WriteString("\tID string `json:\"id\"`\n\tAlias string `json:\"alias\"`\n\tHasSourceModules bool `json:\"has_source_modules\"`\n\tExportedModules []string `json:\"exported_modules\"`\n\tModules map[string][]byte `json:\"modules\"`\n\tSourceModuleRoot string `json:\"source_module_root,omitempty\"`\n}\n\n")
	source.WriteString("func bundleSourceModuleRoot(bundle flowcompiler.Bundle) string {\n\tfield := reflect.ValueOf(bundle).FieldByName(\"SourceModuleRoot\")\n\tif field.IsValid() && field.Kind() == reflect.String { return field.String() }\n\treturn \"\"\n}\n\n")
	source.WriteString("func run() error {\n\tif len(os.Args) != 2 { return fmt.Errorf(\"output path argument is required\") }\n")
	source.WriteString("\tbundles := []flowcompiler.Bundle{\n")
	for _, item := range imports {
		fmt.Fprintf(&source, "\t\t%s.Bundle(%s),\n", item.alias, item.options)
	}
	source.WriteString("\t}\n")
	for i, item := range imports {
		if item.reqAlias != "" {
			fmt.Fprintf(&source, "\tbundles[%d].Alias = %q\n", i, item.reqAlias)
		}
	}
	source.WriteString("\tsnapshots := make([]snapshot, 0, len(bundles))\n")
	source.WriteString("\tfor _, bundle := range bundles {\n\t\titem := snapshot{ID: bundle.ID, Alias: bundle.Alias, HasSourceModules: bundle.SourceModules != nil, ExportedModules: bundle.ExportedModules, Modules: make(map[string][]byte), SourceModuleRoot: bundleSourceModuleRoot(bundle)}\n")
	source.WriteString("\t\tif bundle.SourceModules != nil {\n\t\t\tif err := fs.WalkDir(bundle.SourceModules, \".\", func(name string, entry fs.DirEntry, err error) error {\n")
	source.WriteString("\t\t\t\tif err != nil { return err }; if entry.IsDir() { return nil }; data, err := fs.ReadFile(bundle.SourceModules, name); if err != nil { return err }; item.Modules[name] = data; return nil\n\t\t\t}); err != nil { return err }\n\t\t}\n")
	source.WriteString("\t\tsnapshots = append(snapshots, item)\n\t}\n")
	source.WriteString("\tdata, err := json.Marshal(snapshots); if err != nil { return err }; return os.WriteFile(os.Args[1], data, 0o600)\n}\n\n")
	source.WriteString("func main() { if err := run(); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) } }\n")
	formatted, err := format.Source([]byte(source.String()))
	if err != nil {
		return nil, fmt.Errorf("harness: format source inspector: %w", err)
	}
	return formatted, nil
}
