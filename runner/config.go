package runner

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfile"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
)

// BuildConfig compiles bundles into execution configuration.
// It has ZERO knowledge of @require, URLs or module paths.
func BuildConfig(bundles []compiler.Bundle) (Config, error) {
	collected, err := collectUniqueBundles(bundles)
	if err != nil {
		return Config{}, err
	}
	serviceProviders, err := buildServiceProviderPlan(collected.bundles)
	if err != nil {
		return Config{}, err
	}

	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		return Config{}, err
	}

	contributions, err := collectBundleContributions(resolver, collected.bundles)
	if err != nil {
		return Config{}, err
	}

	materializers := orderedMaterializers(collected.bundles)
	if validationErr := validateKeywordMappings(resolver); validationErr != nil {
		return Config{}, validationErr
	}
	compileOpts, err := compiler.BundleConfigChecked(collected.bundles...)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Resolver:         resolver,
		FileResolver:     newFileResolver(collected.fileResolvers),
		Directives:       compiler.NewDirectiveTable(contributions.directives...),
		Modifiers:        compiler.NewModifierTable(contributions.modifiers...),
		Operators:        compiler.NewOperatorTable(contributions.operators...),
		Primaries:        compiler.NewPrimaryExtensionTable(contributions.primaries...),
		Materializers:    materializers,
		CompileOpts:      compileOpts,
		ArgSchemas:       collected.argSchemas,
		EventSpecs:       collected.eventSpecs,
		Hooks:            contributions.hooks,
		serviceProviders: serviceProviders,
	}, nil
}

// BuildGeneratedConfig constructs runtime-only config for a source-free
// generated Kernel program. It mounts capability libraries and preserves
// hooks, providers, file resolvers, event metadata, and pipeline wrappers; it
// does not assemble Flow parser tables, source compiler options, or materializers.
func BuildGeneratedConfig(bundles []compiler.RuntimeBundle) (GeneratedConfig, error) {
	resolver, err := compiler.NewDynamicResolver()
	if err != nil {
		return GeneratedConfig{}, err
	}
	serviceProviders, err := buildGeneratedServiceProviderPlan(bundles)
	if err != nil {
		return GeneratedConfig{}, err
	}
	collected, err := mountGeneratedBundles(resolver, bundles)
	if err != nil {
		return GeneratedConfig{}, err
	}
	return GeneratedConfig{
		Resolver:         resolver,
		FileResolver:     newFileResolver(collected.fileResolvers),
		PipelineWrappers: collected.wrappers,
		ArgSchemas:       collected.argSchemas,
		EventSpecs:       collected.eventSpecs,
		Hooks:            collected.hooks,
		serviceProviders: serviceProviders,
	}, nil
}

type generatedBundleMetadata struct {
	fileResolvers map[xfile.Provider][]xfile.Resolver
	argSchemas    map[string][]compiler.ArgFieldSpec
	eventSpecs    []compiler.MountedEventSpec
	hooks         []action.AnyHook
	wrappers      []compiler.PipelineWrapFunc
}

func mountGeneratedBundles(resolver *compiler.DynamicResolver, bundles []compiler.RuntimeBundle) (generatedBundleMetadata, error) {
	metadata := generatedBundleMetadata{
		fileResolvers: make(map[xfile.Provider][]xfile.Resolver),
		argSchemas:    make(map[string][]compiler.ArgFieldSpec),
	}
	seenBundles := make(map[string]struct{}, len(bundles))
	seenAliases := make(map[string]string)
	seenLibraries := make(map[string]string)
	seenEvents := make(map[string]string)
	seenSubjects := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		if err := validateGeneratedBundleIdentity(bundle, seenBundles, seenAliases); err != nil {
			return generatedBundleMetadata{}, err
		}
		if err := mountGeneratedLibraries(resolver, bundle, seenLibraries); err != nil {
			return generatedBundleMetadata{}, err
		}
		if err := collectGeneratedMetadata(&metadata, bundle, seenEvents, seenSubjects); err != nil {
			return generatedBundleMetadata{}, err
		}
	}
	return metadata, nil
}

func validateGeneratedBundleIdentity(bundle *compiler.RuntimeBundle, seenBundles map[string]struct{}, seenAliases map[string]string) error {
	if strings.TrimSpace(bundle.ID) == "" {
		return errors.New("generated bundle: ID is required")
	}
	if _, duplicate := seenBundles[bundle.ID]; duplicate {
		return fmt.Errorf("duplicate generated bundle %q", bundle.ID)
	}
	seenBundles[bundle.ID] = struct{}{}
	if bundle.Alias == "" {
		return nil
	}
	if !compiler.IsValidNamespaceQualifier(bundle.Alias) {
		return fmt.Errorf("bundle %q: invalid @require namespace qualifier %q", bundle.ID, bundle.Alias)
	}
	if previous, duplicate := seenAliases[bundle.Alias]; duplicate {
		return fmt.Errorf("duplicate @require namespace qualifier %q in bundles %q and %q", bundle.Alias, previous, bundle.ID)
	}
	seenAliases[bundle.Alias] = bundle.ID
	return nil
}

func mountGeneratedLibraries(resolver *compiler.DynamicResolver, bundle *compiler.RuntimeBundle, seen map[string]string) error {
	for index := range bundle.Libraries {
		library := &bundle.Libraries[index]
		if previous, duplicate := seen[library.Name]; duplicate {
			return fmt.Errorf("duplicate library %q in bundles %q and %q", library.Name, previous, bundle.ID)
		}
		seen[library.Name] = bundle.ID
		var err error
		if bundle.Alias != "" {
			err = resolver.MountWithAlias(*library, bundle.Alias)
		} else {
			err = resolver.Mount(*library)
		}
		if err != nil {
			return fmt.Errorf("bundle %q library %q: mount: %w", bundle.ID, library.Name, err)
		}
	}
	return nil
}

func collectGeneratedMetadata(metadata *generatedBundleMetadata, bundle *compiler.RuntimeBundle, seenEvents, seenSubjects map[string]string) error {
	metadata.hooks = append(metadata.hooks, bundle.Hooks...)
	metadata.wrappers = append(metadata.wrappers, bundle.PipelineWrappers...)
	for _, binding := range bundle.FileResolvers {
		if strings.TrimSpace(string(binding.Provider)) == "" || binding.Resolver == nil {
			return fmt.Errorf("bundle %q: invalid file resolver binding", bundle.ID)
		}
		metadata.fileResolvers[binding.Provider] = append(metadata.fileResolvers[binding.Provider], binding.Resolver)
	}
	for name, fields := range bundle.ArgSchemas {
		if _, duplicate := metadata.argSchemas[name]; duplicate {
			return fmt.Errorf("duplicate generated argument schema %q in bundle %q", name, bundle.ID)
		}
		metadata.argSchemas[name] = slices.Clone(fields)
	}
	for _, event := range bundle.EventSpecs {
		if previous, duplicate := seenEvents[event.Name]; duplicate {
			return fmt.Errorf("duplicate generated event %q in bundles %q and %q", event.Name, previous, bundle.ID)
		}
		if previous, duplicate := seenSubjects[event.Subject]; duplicate {
			return fmt.Errorf("duplicate generated event subject %q in bundles %q and %q", event.Subject, previous, bundle.ID)
		}
		seenEvents[event.Name], seenSubjects[event.Subject] = bundle.ID, bundle.ID
		metadata.eventSpecs = append(metadata.eventSpecs, event)
	}
	return nil
}

func buildGeneratedServiceProviderPlan(bundles []compiler.RuntimeBundle) ([]contracts.ServiceProvider, error) {
	var entries []bundledServiceProvider
	var required []string
	var typed []typedServiceRequirement
	for i := range bundles {
		bundle := &bundles[i]
		bundleRequired := make(map[string]struct{}, len(bundle.RequiredServices))
		for j := range bundle.ServiceProviders {
			provider := bundle.ServiceProviders[j]
			provider.Provides = slices.Clone(provider.Provides)
			provider.Requires = slices.Clone(provider.Requires)
			provider.SlotTypes = maps.Clone(provider.SlotTypes)
			entries = append(entries, bundledServiceProvider{provider: provider, bundleID: bundle.ID})
		}
		for _, slot := range bundle.RequiredServices {
			if _, duplicate := bundleRequired[slot]; duplicate {
				return nil, fmt.Errorf("bundle %q declares duplicate required service slot %q", bundle.ID, slot)
			}
			bundleRequired[slot] = struct{}{}
			required = append(required, slot)
		}
		for _, slot := range slices.Sorted(maps.Keys(bundle.RequiredServiceTypes)) {
			required = append(required, slot)
			typed = append(typed, typedServiceRequirement{bundleID: bundle.ID, slot: slot, want: bundle.RequiredServiceTypes[slot]})
		}
	}
	slices.SortFunc(entries, func(a, b bundledServiceProvider) int {
		if order := cmp.Compare(a.provider.ID, b.provider.ID); order != 0 {
			return order
		}
		return cmp.Compare(a.bundleID, b.bundleID)
	})
	if err := validateServiceProviderEntries(entries); err != nil {
		return nil, err
	}
	providersBySlot, err := serviceProvidersBySlot(entries)
	if err != nil {
		return nil, err
	}
	slices.Sort(required)
	required = slices.Compact(required)
	if err := validateRequiredServices(required, providersBySlot); err != nil {
		return nil, err
	}
	if err := validateTypedServiceRequirements(typed, entries); err != nil {
		return nil, err
	}
	return orderServiceProviders(entries, providersBySlot)
}

type bundledServiceProvider struct {
	provider contracts.ServiceProvider
	bundleID string
}

// buildServiceProviderPlan validates declarations without invoking factories,
// then orders providers by dependencies with provider ID as the stable tie-breaker.
func buildServiceProviderPlan(bundles []compiler.Bundle) ([]contracts.ServiceProvider, error) {
	entries, required, typed, err := collectServiceProviderDeclarations(bundles)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b bundledServiceProvider) int {
		if order := cmp.Compare(a.provider.ID, b.provider.ID); order != 0 {
			return order
		}
		return cmp.Compare(a.bundleID, b.bundleID)
	})

	if validationErr := validateServiceProviderEntries(entries); validationErr != nil {
		return nil, validationErr
	}
	providersBySlot, err := serviceProvidersBySlot(entries)
	if err != nil {
		return nil, err
	}
	slices.Sort(required)
	required = slices.Compact(required)
	if err := validateRequiredServices(required, providersBySlot); err != nil {
		return nil, err
	}
	if err := validateTypedServiceRequirements(typed, entries); err != nil {
		return nil, err
	}
	return orderServiceProviders(entries, providersBySlot)
}

// typedServiceRequirement is one bundle's declaration of the Go type it
// resolves from a service slot.
type typedServiceRequirement struct {
	bundleID string
	slot     string
	want     reflect.Type
}

func collectServiceProviderDeclarations(bundles []compiler.Bundle) ([]bundledServiceProvider, []string, []typedServiceRequirement, error) {
	var entries []bundledServiceProvider
	var required []string
	var typed []typedServiceRequirement
	for bundleIndex := range bundles {
		bundle := &bundles[bundleIndex]
		bundleRequired := make(map[string]struct{}, len(bundle.RequiredServices))
		for providerIndex := range bundle.ServiceProviders {
			provider := bundle.ServiceProviders[providerIndex]
			provider.Provides = slices.Clone(provider.Provides)
			provider.Requires = slices.Clone(provider.Requires)
			provider.SlotTypes = maps.Clone(provider.SlotTypes)
			entries = append(entries, bundledServiceProvider{provider: provider, bundleID: bundle.ID})
		}
		for _, slot := range bundle.RequiredServices {
			if _, duplicate := bundleRequired[slot]; duplicate {
				return nil, nil, nil, fmt.Errorf("bundle %q declares duplicate required service slot %q", bundle.ID, slot)
			}
			bundleRequired[slot] = struct{}{}
			required = append(required, slot)
		}
		for _, slot := range slices.Sorted(maps.Keys(bundle.RequiredServiceTypes)) {
			want := bundle.RequiredServiceTypes[slot]
			required = append(required, slot)
			typed = append(typed, typedServiceRequirement{bundleID: bundle.ID, slot: slot, want: want})
		}
	}
	return entries, required, typed, nil
}

func validateServiceProviderEntries(entries []bundledServiceProvider) error {
	for entryIndex := range entries {
		entry := &entries[entryIndex]
		provider := entry.provider
		if !contracts.ValidServiceName(provider.ID) {
			return fmt.Errorf("bundle %q: invalid service provider ID %q", entry.bundleID, provider.ID)
		}
		if provider.New == nil {
			return fmt.Errorf("service provider %q has a nil factory", provider.ID)
		}
		if len(provider.Provides) == 0 {
			return fmt.Errorf("service provider %q declares no service slots", provider.ID)
		}
		if err := validateServiceNames(provider.ID, "provided", provider.Provides); err != nil {
			return err
		}
		if err := validateServiceNames(provider.ID, "dependency", provider.Requires); err != nil {
			return err
		}
	}
	for entryIndex := 1; entryIndex < len(entries); entryIndex++ {
		previous := entries[entryIndex-1].provider.ID
		current := entries[entryIndex].provider.ID
		if previous == current {
			return fmt.Errorf("duplicate service provider ID %q", current)
		}
	}
	return nil
}

func serviceProvidersBySlot(entries []bundledServiceProvider) (map[string]string, error) {
	providersBySlot := make(map[string]string)
	for entryIndex := range entries {
		provider := entries[entryIndex].provider
		for _, slot := range provider.Provides {
			if previous, exists := providersBySlot[slot]; exists {
				return nil, fmt.Errorf("ambiguous service slot %q is provided by %q and %q", slot, previous, provider.ID)
			}
			providersBySlot[slot] = provider.ID
		}
	}
	for entryIndex := range entries {
		provider := entries[entryIndex].provider
		for _, dependency := range provider.Requires {
			if _, exists := providersBySlot[dependency]; !exists {
				return nil, fmt.Errorf("service provider %q requires missing service slot %q", provider.ID, dependency)
			}
		}
	}
	return providersBySlot, nil
}

func validateRequiredServices(required []string, providersBySlot map[string]string) error {
	for _, slot := range required {
		if _, exists := providersBySlot[slot]; !exists {
			return xerr.Validation(fmt.Sprintf("required service slot %q has no provider", slot))
		}
	}
	return nil
}

// validateTypedServiceRequirements checks, before anything runs, that each
// provider can satisfy the Go type its consumers resolve. A provider that does
// not declare a type for a slot with a typed consumer is rejected: an
// undeclared type cannot be verified, so it must not pass silently.
func validateTypedServiceRequirements(typed []typedServiceRequirement, entries []bundledServiceProvider) error {
	declared := make(map[string]reflect.Type)
	providerBySlot := make(map[string]string)
	for entryIndex := range entries {
		provider := entries[entryIndex].provider
		for _, slot := range provider.Provides {
			providerBySlot[slot] = provider.ID
			if slotType, ok := provider.SlotTypes[slot]; ok {
				declared[slot] = slotType
			}
		}
	}
	for _, requirement := range typed {
		got, ok := declared[requirement.slot]
		if !ok {
			return xerr.Validation(fmt.Sprintf("bundle %q requires service slot %q as %s, but provider %q does not declare the slot's Go type",
				requirement.bundleID, requirement.slot, requirement.want, providerBySlot[requirement.slot]))
		}
		if !got.AssignableTo(requirement.want) {
			return xerr.Validation(fmt.Sprintf("bundle %q requires service slot %q as %s, but provider %q declares %s, which is not assignable to it",
				requirement.bundleID, requirement.slot, requirement.want, providerBySlot[requirement.slot], got))
		}
	}
	return nil
}

func orderServiceProviders(entries []bundledServiceProvider, providersBySlot map[string]string) ([]contracts.ServiceProvider, error) {
	providersByID := make(map[string]contracts.ServiceProvider, len(entries))
	dependencies := make(map[string]map[string]struct{}, len(entries))
	dependents := make(map[string][]string, len(entries))
	for entryIndex := range entries {
		entry := entries[entryIndex]
		provider := entry.provider
		providersByID[provider.ID] = provider
		dependencies[provider.ID] = make(map[string]struct{})
		for _, slot := range provider.Requires {
			dependencyID := providersBySlot[slot]
			dependencies[provider.ID][dependencyID] = struct{}{}
		}
	}
	for providerID, dependencyIDs := range dependencies {
		for dependencyID := range dependencyIDs {
			dependents[dependencyID] = append(dependents[dependencyID], providerID)
		}
	}

	ready := make([]string, 0, len(entries))
	for _, entry := range entries {
		if len(dependencies[entry.provider.ID]) == 0 {
			ready = append(ready, entry.provider.ID)
		}
	}
	plan := make([]contracts.ServiceProvider, 0, len(entries))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		plan = append(plan, providersByID[id])
		for _, dependent := range dependents[id] {
			delete(dependencies[dependent], id)
			if len(dependencies[dependent]) == 0 {
				ready = append(ready, dependent)
				slices.Sort(ready)
			}
		}
	}
	if len(plan) != len(entries) {
		return nil, serviceProviderCycleError(dependencies)
	}
	return plan, nil
}

func serviceProviderCycleError(dependencies map[string]map[string]struct{}) error {
	var cycle []string
	for id, deps := range dependencies {
		if len(deps) > 0 {
			cycle = append(cycle, id)
		}
	}
	slices.Sort(cycle)
	return fmt.Errorf("service provider dependency cycle involving %s", strings.Join(cycle, ", "))
}

func validateServiceNames(providerID, kind string, names []string) error {
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !contracts.ValidServiceName(name) {
			return fmt.Errorf("service provider %q has invalid %s service slot name %q", providerID, kind, name)
		}
		if _, duplicate := seen[name]; duplicate {
			return fmt.Errorf("service provider %q declares duplicate %s service slot %q", providerID, kind, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

type uniqueBundleSet struct {
	bundles       []compiler.Bundle
	fileResolvers map[xfile.Provider][]xfile.Resolver
	argSchemas    map[string][]compiler.ArgFieldSpec
	eventSpecs    []compiler.MountedEventSpec
}

func collectUniqueBundles(bundles []compiler.Bundle) (uniqueBundleSet, error) {
	collected := uniqueBundleSet{
		bundles:       make([]compiler.Bundle, 0, len(bundles)),
		fileResolvers: make(map[xfile.Provider][]xfile.Resolver),
		argSchemas:    make(map[string][]compiler.ArgFieldSpec),
	}
	seenBundles := make(map[string]struct{}, len(bundles))
	seenLibraries := make(map[string]string)
	seenAliases := make(map[string]string)

	for i := range bundles {
		bundle := bundles[i]
		if err := compiler.ValidateBundle(bundle); err != nil {
			return uniqueBundleSet{}, err
		}
		if _, ok := seenBundles[bundle.ID]; ok {
			return uniqueBundleSet{}, fmt.Errorf("duplicate bundle %q", bundle.ID)
		}
		seenBundles[bundle.ID] = struct{}{}
		if bundle.Alias != "" {
			if previous, ok := seenAliases[bundle.Alias]; ok {
				return uniqueBundleSet{}, fmt.Errorf("duplicate @require namespace qualifier %q in bundles %q and %q", bundle.Alias, previous, bundle.ID)
			}
			seenAliases[bundle.Alias] = bundle.ID
		}
		for j := range bundle.Libraries {
			library := bundle.Libraries[j]
			if previous, ok := seenLibraries[library.Name]; ok {
				return uniqueBundleSet{}, fmt.Errorf("duplicate library %q in bundles %q and %q", library.Name, previous, bundle.ID)
			}
			seenLibraries[library.Name] = bundle.ID
		}
		for _, binding := range bundle.FileResolvers {
			collected.fileResolvers[binding.Provider] = append(collected.fileResolvers[binding.Provider], binding.Resolver)
		}
		collected.bundles = append(collected.bundles, bundle)
	}

	argSchemas, err := compiler.BundleArgumentSchemas(collected.bundles...)
	if err != nil {
		return uniqueBundleSet{}, err
	}
	collected.argSchemas = argSchemas
	eventSpecs, err := compiler.BundleEventSpecs(collected.bundles...)
	if err != nil {
		return uniqueBundleSet{}, err
	}
	collected.eventSpecs = eventSpecs
	return collected, nil
}

type bundleContributions struct {
	directives []compiler.Directive
	modifiers  []compiler.Modifier
	operators  []compiler.Operator
	primaries  []compiler.PrimaryExtension
	hooks      []action.AnyHook
}

func collectBundleContributions(resolver *compiler.DynamicResolver, bundles []compiler.Bundle) (bundleContributions, error) {
	var contributions bundleContributions
	for i := range bundles {
		bundle := bundles[i]
		contributions.directives = append(contributions.directives, bundle.Directives...)
		contributions.modifiers = append(contributions.modifiers, bundle.Modifiers...)
		contributions.operators = append(contributions.operators, bundle.Operators...)
		contributions.primaries = append(contributions.primaries, bundle.Primaries...)
		contributions.hooks = append(contributions.hooks, bundle.Hooks...)
		for j := range bundle.Libraries {
			if err := mountBundleLibrary(resolver, bundle, bundle.Libraries[j]); err != nil {
				return bundleContributions{}, err
			}
		}
	}
	return contributions, nil
}

func mountBundleLibrary(resolver *compiler.DynamicResolver, bundle compiler.Bundle, library action.Library) error {
	var err error
	if bundle.Alias != "" {
		err = resolver.MountWithAlias(library, bundle.Alias)
	} else {
		err = resolver.Mount(library)
	}
	if err != nil {
		return fmt.Errorf("bundle %q library %q: mount: %w", bundle.ID, library.Name, err)
	}
	return nil
}

func orderedMaterializers(bundles []compiler.Bundle) []compiler.Materializer {
	ordered := slices.Clone(bundles)
	slices.SortStableFunc(ordered, func(a, b compiler.Bundle) int {
		return cmp.Compare(a.MaterializePhase, b.MaterializePhase)
	})
	var materializers []compiler.Materializer
	for i := range ordered {
		bundle := &ordered[i]
		if bundle.Materialize == nil {
			continue
		}
		materializer := bundle.Materialize
		alias := bundle.Alias
		wrapped := func(req compiler.MaterializeReq) error {
			req.Alias = alias
			return materializer(req)
		}
		materializers = append(materializers, wrapped)
	}
	return materializers
}

func validateKeywordMappings(resolver *compiler.DynamicResolver) error {
	for _, mapping := range compiler.KeywordMappings() {
		if _, ok := resolver.Action(mapping.Target); !ok {
			return fmt.Errorf(
				"core: native keyword %q targets missing action %q",
				mapping.Keyword, mapping.Target)
		}
	}
	return nil
}
