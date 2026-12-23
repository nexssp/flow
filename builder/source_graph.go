package builder

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

// buildSources collects the existing preprocessor's lifecycle. It neither
// replaces SourceLoader nor parses include paths, directives or metadata.
func buildSources(ctx context.Context, path string) ([]compiler.BuildSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return buildSourcesFrom(ctx, path, string(data))
}

func buildSourcesWithBundleModules(ctx context.Context, path string, bundles []compiler.Bundle) ([]compiler.BuildSource, error) {
	return buildSourcesWithBundleModulesAndDirectives(ctx, path, bundles, nil)
}

func buildSourcesWithBundleModulesAndDirectives(ctx context.Context, path string, bundles []compiler.Bundle, directives *compiler.DirectiveTable) ([]compiler.BuildSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ctx = compiler.WithBundleSourceModulesForPreflight(ctx, bundles)
	return buildSourcesFromWithDirectives(ctx, path, string(data), directives)
}

func buildSourcesFrom(ctx context.Context, path, source string) ([]compiler.BuildSource, error) {
	return buildSourcesFromWithDirectives(ctx, path, source, nil)
}

func buildSourcesFromWithDirectives(ctx context.Context, path, source string, directives *compiler.DirectiveTable) ([]compiler.BuildSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	var sources []compiler.BuildSource
	ctx = compiler.WithPreprocessObserver(ctx, func(event compiler.PreprocessEvent) {
		sources = append(sources, compiler.BuildSource{
			File: event.File, Raw: event.Source, Clean: event.Clean,
			Metadata: event.Metadata, Directives: event.Directives,
		})
	})
	if directives == nil {
		directives, err = nativeDirectives()
		if err != nil {
			return nil, err
		}
	}
	_, _, err = compiler.Preprocess(ctx, directives, source, path)
	if err != nil {
		return nil, err
	}
	return sources, nil
}

func nativeBundlesForSources(sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]nativeBundleInfo, error) {
	plan, err := planNativeBuild(sources, requirements, all)
	if err != nil {
		return nil, err
	}
	requirements = append([]require.Requirement(nil), requirements...)
	for i := range sources {
		if sources[i].Metadata == nil {
			continue
		}
		raw, exists := sources[i].Metadata["require"]
		if !exists {
			continue
		}
		fromSource, ok := raw.([]require.Requirement)
		if !ok {
			return nil, fmt.Errorf("builder: source %d requirement metadata has type %T, want []require.Requirement", i+1, raw)
		}
		requirements = append(requirements, fromSource...)
	}
	bundles := make([]nativeBundleInfo, 0, len(plan))
	for _, entry := range plan {
		bundle := nativeBundleInfo{id: entry.ID, pkg: entry.ImportPath}
		if requirement, ok := nativeRequirementFor(entry, requirements); ok {
			bundle.options = requirement.Options
			bundle.alias = requirement.Alias
		}
		bundles = append(bundles, bundle)
	}
	return bundles, nil
}

func nativeRequirementFor(bundle NativeBundle, requirements []require.Requirement) (require.Requirement, bool) {
	for i := range requirements {
		requirement := requirements[i]
		if requirement.Import == bundle.ID || requirement.Import == bundle.ImportPath ||
			requirement.PackagePath == bundle.ID || requirement.PackagePath == bundle.ImportPath {
			return requirement, true
		}
	}
	return require.Requirement{}, false
}
