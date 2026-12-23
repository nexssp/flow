// Package buildplan selects the shipped native Go packages a Flow build needs.
// It is shared by the complete native preset (native.PlanBuild) and by
// generated harnesses that only link a selected subset of native bundles.
package buildplan

import (
	"fmt"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/require"
)

// ShippedExtensionImportPrefix is the import prefix of shipped native bundles.
const ShippedExtensionImportPrefix = "github.com/nexssp/flow/extensions/"

// Bundle identifies a shipped native Go package needed by a build.
type Bundle struct {
	ID         string
	ImportPath string
}

// Native composes the supplied default bundles, mandatory grammar providers,
// and explicitly required bundles into the set a generated build must import.
func Native(defaults, descriptors []compiler.Bundle, sources []compiler.BuildSource, requirements []require.Requirement, all bool) ([]Bundle, error) {
	roots, err := grammarRoots(defaults)
	if err != nil {
		return nil, err
	}
	if all {
		for i := range defaults {
			roots = append(roots, defaults[i].ID)
		}
	} else {
		selected, usageErr := compiler.AnalyzeBuildUsage(defaults, sources)
		if usageErr != nil {
			return nil, usageErr
		}
		roots = append(roots, selected...)
	}
	targets, err := requirementTargets(sources, requirements)
	if err != nil {
		return nil, err
	}
	explicit, err := explicitRoots(descriptors, targets)
	if err != nil {
		return nil, err
	}
	roots = append(roots, explicit...)
	resolved, err := compiler.ResolveBuildBundles(descriptors, roots)
	if err != nil {
		return nil, err
	}
	out := make([]Bundle, 0, len(resolved))
	for i := range resolved {
		id := resolved[i].ID
		out = append(out, Bundle{ID: id, ImportPath: ShippedExtensionImportPrefix + id})
	}
	return out, nil
}

func grammarRoots(bundles []compiler.Bundle) ([]string, error) {
	owners := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		for j := range bundle.Libraries {
			for _, registered := range bundle.Libraries[j].Actions {
				if meta := registered.Describe(); meta != nil {
					owners[meta.Name] = bundle.ID
				}
			}
		}
	}
	seen := make(map[string]bool)
	var roots []string
	for _, binding := range compiler.KeywordMappings() {
		owner, exists := owners[binding.Target]
		if !exists {
			return nil, fmt.Errorf("native build: grammar keyword %q targets missing action %q", binding.Keyword, binding.Target)
		}
		if !seen[owner] {
			seen[owner] = true
			roots = append(roots, owner)
		}
	}
	return roots, nil
}

func requirementTargets(sources []compiler.BuildSource, requirements []require.Requirement) (map[string]bool, error) {
	targets := make(map[string]bool)
	collect := func(entries []require.Requirement) error {
		for i := range entries {
			target := entries[i].PackagePath
			if target == "" {
				target = entries[i].Import
			}
			if target == "" {
				return fmt.Errorf("native build: requirement %d has an empty import and package path", i+1)
			}
			targets[target] = true
		}
		return nil
	}
	if err := collect(requirements); err != nil {
		return nil, err
	}
	for i := range sources {
		entries, err := require.FromMeta(sources[i].Metadata)
		if err != nil {
			return nil, fmt.Errorf("native build: source %d requirement metadata: %w", i+1, err)
		}
		if err := collect(entries); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func explicitRoots(bundles []compiler.Bundle, targets map[string]bool) ([]string, error) {
	explicit := make(map[string]bool)
	var roots []string
	for i := range bundles {
		id := bundles[i].ID
		if targets[id] || targets[ShippedExtensionImportPrefix+id] {
			explicit[id] = true
			roots = append(roots, id)
		}
	}
	for i := range bundles {
		bundle := &bundles[i]
		if !explicit[bundle.ID] {
			continue
		}
		for _, replaced := range bundle.Build.Replaces {
			if explicit[replaced] {
				return nil, fmt.Errorf("native build: @require %s conflicts with @require %s; %s replaces %s", replaced, bundle.ID, bundle.ID, replaced)
			}
		}
	}
	return roots, nil
}
