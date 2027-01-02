package compiler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xfile"

	"github.com/nexssp/flow/compiler/contracts"
)

type PreprocessContributions struct {
	Primaries   []PrimaryExtension
	CompileOpts []CompileOption
	// PrecompiledBareActionSafe is retained for source compatibility. Parser
	// primaries are accepted by generated builds, whose lowering rejects any AST
	// node type that the bare-action subset cannot represent.
	PrecompiledBareActionSafe bool
}

type SelfTestFeature struct {
	Name  string
	DSL   string
	Files map[string]string
	// SyntaxOnly marks fixtures that must be compiled but never executed by
	// the ordinary self-test path. Fixtures opt in with `# @syntax-only`.
	SyntaxOnly bool
	Skip       string
	// DiscoveryError is a fixture-enumeration failure that self-test must fail on.
	DiscoveryError     string
	Source             string
	ExpectCompileError string
}

type SelfTestSection struct {
	Name     string
	Features []SelfTestFeature
}

// ShutdownFunc releases a resource explicitly owned by a bundle.
// Implementations must honor ctx so host shutdown remains bounded.
type ShutdownFunc func(context.Context) error

// ScopeInheritFunc copies extension-owned declarations from a parent
// compilation scope into a child scope before the child's directives run.
// The parent metadata is read-only; the callback should copy values it keeps.
type ScopeInheritFunc func(parentMeta, childMeta map[string]any) error

// FileResolverBinding routes references from one provider to its resolver.
type FileResolverBinding struct {
	Provider xfile.Provider
	Resolver xfile.Resolver
}

// BuildExtension describes the source-level dependencies of a bundle for
// generated Go builds. It is deliberately a token-level linking contract,
// not an AST-level guarantee that every selected action executes.
type BuildExtension struct {
	Always    bool
	Modifiers []string
	Requires  []string
	Replaces  []string
	Sources   func(meta map[string]any) []string
}

// EventSpec describes one bundle-owned runtime fact. Name is the canonical
// source symbol; Subject is the canonical EventPublisher subject. Bundle
// aliases affect only the source/catalog name.
type EventSpec struct {
	Name        string
	Subject     string
	Description string
	PayloadType reflect.Type
}

// MountedEventSpec is the alias-aware compiler view of a bundle event.
type MountedEventSpec struct {
	Name        string // source symbol and Catalog name
	Subject     string // canonical EventPublisher subject
	BundleID    string
	Description string
	PayloadType reflect.Type
}

// Bundle is one extension distribution.
type Bundle struct {
	ID          string
	Alias       string // Local @require qualifier replacing library namespaces for this compilation.
	Libraries   []action.Library
	Directives  []Directive
	Modifiers   []Modifier
	Operators   []Operator
	Primaries   []PrimaryExtension
	Materialize Materializer
	// MaterializePhase defaults to MaterializeDeclarations; see materializer-lifecycle.md.
	MaterializePhase MaterializePhase
	OnPreprocess     func(meta map[string]any) PreprocessContributions
	// InheritScope copies extension-owned compile metadata into a child scope
	// before child directives run. Implement it when child preprocessing depends
	// on parent declarations; propagation is opt-in per bundle, and this callback
	// must merge into child metadata rather than replacing other extensions' data.
	// Treat parentMeta as read-only and copy values retained by the child.
	InheritScope ScopeInheritFunc
	AtomAdvise   func(atom *Atom, builder *action.Builder[any, any]) error
	WrapPipeline func(meta map[string]any, inner action.AnyAction) (action.AnyAction, error)
	// PrecompiledBareActionSafe asserts that this bundle's compile-time action
	// transformations are either inert for the bare-action subset or preserved
	// by the generated runner. Custom bundles must leave this false unless they
	// have verified that contract; generated builds reject unclassified hooks.
	PrecompiledBareActionSafe bool
	Hooks                     []action.AnyHook
	FileResolvers             []FileResolverBinding

	ArgSchemas map[string][]ArgFieldSpec
	// DeclarationResolvers resolve declaration names owned by this bundle.
	// Kinds are stable identifiers and are not rewritten by the bundle alias.
	DeclarationResolvers map[string]DeclarationResolver
	Events               []EventSpec

	AcceptedOptions []string
	// ValidateOptions checks parsed @require values during bundle composition,
	// including sources without executable atoms.
	ValidateOptions func() error
	Symbols         []SymbolNamespace

	SelfTest func() []SelfTestSection
	Fixtures fs.FS
	// SourceModules contains compile-time .nflow sources addressable through
	// @include. Only paths listed in ExportedModules are visible to consumers.
	SourceModules   fs.FS
	ExportedModules []string
	// SourceModuleRoot is the on-disk directory corresponding to the root of
	// SourceModules. It provides a filesystem base for relative @require paths.
	SourceModuleRoot string

	// Shutdowns are invoked by the runner host after the outer invocation
	// completes. Compile and Execute do not close bundle resources.
	Shutdowns []ShutdownFunc

	// ServiceProviders declare invocation-scoped runtime service providers.
	// RequiredServices lists slots that must be available during execution.
	// RequiredServiceTypes also requires a slot and states the Go type the
	// bundle resolves from it (for example with contracts.GetService[T]).
	// BuildConfig checks the provider's declared SlotTypes against it.
	ServiceProviders     []contracts.ServiceProvider
	RequiredServices     []string
	RequiredServiceTypes map[string]reflect.Type

	// Build contributes optional source-level build planning metadata.
	Build BuildExtension
}

// RuntimeBundle is the source-free subset of a Bundle used by generated
// executables. It deliberately has no directives, parser extensions, operators,
// materializers, or source metadata, so its type graph cannot retain Flow's
// parser merely because runtime configuration carries a bundle value.
// EventSpecs and ArgSchemas use mounted names when Alias is non-empty.
type RuntimeBundle struct {
	ID                   string
	Alias                string
	Libraries            []action.Library
	Hooks                []action.AnyHook
	FileResolvers        []FileResolverBinding
	ArgSchemas           map[string][]ArgFieldSpec
	EventSpecs           []MountedEventSpec
	PipelineWrappers     []PipelineWrapFunc
	Shutdowns            []ShutdownFunc
	ServiceProviders     []contracts.ServiceProvider
	RequiredServices     []string
	RequiredServiceTypes map[string]reflect.Type
}

// BundleWithFileResolver returns a copy of bundle with one additional typed
// file-resolver binding. runner.BuildConfig composes bindings across bundles.
func BundleWithFileResolver(bundle Bundle, provider xfile.Provider, resolver xfile.Resolver) Bundle {
	bundle.FileResolvers = slices.Clone(bundle.FileResolvers)
	bundle.FileResolvers = append(bundle.FileResolvers, FileResolverBinding{Provider: provider, Resolver: resolver})
	return bundle
}

func ValidateBundle(b Bundle) error {
	if strings.TrimSpace(b.ID) == "" {
		return errors.New("bundle: ID is required")
	}
	switch b.MaterializePhase {
	case MaterializeDeclarations, MaterializeCompositions:
	default:
		return xerr.Validation(fmt.Sprintf("bundle %q: invalid materialize phase %d", b.ID, b.MaterializePhase))
	}
	if b.Alias != "" && !IsValidNamespaceQualifier(b.Alias) {
		return fmt.Errorf("bundle %q: invalid @require namespace qualifier %q", b.ID, b.Alias)
	}
	if err := validateBundleSourceModules(b); err != nil {
		return err
	}
	if err := validateBundleServiceSlots(b); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(b.Libraries))
	for i := range b.Libraries {
		lib := b.Libraries[i]
		name := strings.TrimSpace(lib.Name)
		if name == "" {
			return fmt.Errorf("bundle %q: library %d has empty name", b.ID, i)
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("bundle %q: duplicate library %q", b.ID, name)
		}
		seen[name] = struct{}{}
	}
	if err := validateBundleEvents(b.ID, b.Events); err != nil {
		return err
	}
	for i, binding := range b.FileResolvers {
		provider := string(binding.Provider)
		if provider == "" || strings.TrimSpace(provider) != provider {
			return fmt.Errorf("bundle %q: file resolver %d has an invalid provider", b.ID, i)
		}
		if binding.Resolver == nil {
			return fmt.Errorf("bundle %q: file resolver %q is nil", b.ID, provider)
		}
	}

	seenNamespaces := make(map[string]struct{}, len(b.Symbols))
	for i := range b.Symbols {
		ns := b.Symbols[i]
		if strings.TrimSpace(ns.Name) == "" {
			return fmt.Errorf("bundle %q: symbol namespace %d has empty name", b.ID, i)
		}
		if len(ns.Symbols) == 0 {
			return fmt.Errorf("bundle %q: symbol namespace %q has no symbols", b.ID, ns.Name)
		}
		if _, dup := seenNamespaces[ns.Name]; dup {
			return fmt.Errorf("bundle %q: duplicate symbol namespace %q", b.ID, ns.Name)
		}
		seenNamespaces[ns.Name] = struct{}{}
	}
	return nil
}

func validateBundleServiceSlots(b Bundle) error {
	for _, slot := range b.RequiredServices {
		if !contracts.ValidServiceName(slot) {
			return xerr.Validation(fmt.Sprintf("bundle %q: invalid required service slot name %q", b.ID, slot))
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(b.RequiredServiceTypes)) {
		if !contracts.ValidServiceName(slot) {
			return xerr.Validation(fmt.Sprintf("bundle %q: invalid required service slot name %q", b.ID, slot))
		}
		if b.RequiredServiceTypes[slot] == nil {
			return xerr.Validation(fmt.Sprintf("bundle %q declares a nil Go type for required service slot %q", b.ID, slot))
		}
	}
	for _, provider := range b.ServiceProviders {
		provided := make(map[string]struct{}, len(provider.Provides))
		for _, slot := range provider.Provides {
			provided[slot] = struct{}{}
		}
		for _, slot := range slices.Sorted(maps.Keys(provider.SlotTypes)) {
			if !contracts.ValidServiceName(slot) {
				return xerr.Validation(fmt.Sprintf("bundle %q: service provider %q declares an invalid typed slot name %q", b.ID, provider.ID, slot))
			}
			if _, ok := provided[slot]; !ok {
				return xerr.Validation(fmt.Sprintf("bundle %q: service provider %q declares a Go type for slot %q that it does not provide", b.ID, provider.ID, slot))
			}
			if provider.SlotTypes[slot] == nil {
				return xerr.Validation(fmt.Sprintf("bundle %q: service provider %q declares a nil Go type for slot %q", b.ID, provider.ID, slot))
			}
		}
	}
	return nil
}

func validateBundleEvents(bundleID string, events []EventSpec) error {
	seenEvents := make(map[string]struct{}, len(events))
	seenSubjects := make(map[string]struct{}, len(events))
	for i, event := range events {
		if !validQualifiedCapabilityName(event.Name) {
			return fmt.Errorf("bundle %q: event %d name %q must be a canonical qualified source symbol", bundleID, i, event.Name)
		}
		if _, duplicate := seenEvents[event.Name]; duplicate {
			return fmt.Errorf("bundle %q: duplicate event source symbol %q", bundleID, event.Name)
		}
		seenEvents[event.Name] = struct{}{}
		if !validQualifiedCapabilityName(event.Subject) {
			return fmt.Errorf("bundle %q: event %q subject %q must be a canonical qualified subject", bundleID, event.Name, event.Subject)
		}
		if _, duplicate := seenSubjects[event.Subject]; duplicate {
			return fmt.Errorf("bundle %q: duplicate event publisher subject %q", bundleID, event.Subject)
		}
		seenSubjects[event.Subject] = struct{}{}
		payloadType := event.PayloadType
		for payloadType != nil && payloadType.Kind() == reflect.Pointer {
			payloadType = payloadType.Elem()
		}
		if payloadType == nil || payloadType.Kind() != reflect.Struct {
			return fmt.Errorf("bundle %q: event %q payload type must be a struct", bundleID, event.Name)
		}
	}
	return nil
}

type BundleFactory func(opts map[string]string) Bundle

// RuntimeBundleFactory constructs the source-free runtime capabilities for a
// bundle. Registering it does not retain compiler tables through package init.
type RuntimeBundleFactory func(opts map[string]string) RuntimeBundle

var (
	bundleMu             sync.RWMutex
	bundleFactories      = map[string]BundleFactory{}
	runtimeBundleFactory = map[string]RuntimeBundleFactory{}
)

// Register registers a bundle factory under the given ID.
func Register(id string, factory BundleFactory) {
	registerBundle(id, factory, false)
}

// RegisterBundleOrVerify registers a factory if the ID is unclaimed. Repeated
// registration is accepted when factories have the same code pointer, as with
// the same package-level function. Closures with different captured values may
// share a code pointer and must not be used for this idempotent registration.
// Conflicting factories panic instead of silently shadowing one another.
func RegisterBundleOrVerify(id string, factory BundleFactory) {
	registerBundle(id, factory, true)
}

// RegisterRuntime registers a parser-free runtime bundle constructor. Lookup
// adapts it to a Bundle only when source-side code requests the registered
// factory; generated executables can use the RuntimeBundle directly.
func RegisterRuntime(id string, factory RuntimeBundleFactory) {
	if factory == nil {
		panic("core: RegisterRuntime called with nil factory")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		panic("core: RegisterRuntime called with empty ID")
	}
	bundleMu.Lock()
	defer bundleMu.Unlock()
	if _, exists := bundleFactories[id]; exists {
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	if _, exists := runtimeBundleFactory[id]; exists {
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	runtimeBundleFactory[id] = factory
}

// RegisterPair registers a source bundle factory and/or its parser-free
// runtime counterpart under one bundle ID. At least one factory is required;
// an ID may exist in at most one registration across both registries.
func RegisterPair(id string, factory BundleFactory, runtimeFactory RuntimeBundleFactory) {
	if factory == nil && runtimeFactory == nil {
		panic("core: RegisterPair called with nil factories")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		panic("core: RegisterPair called with empty ID")
	}
	bundleMu.Lock()
	defer bundleMu.Unlock()
	if _, exists := bundleFactories[id]; exists {
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	if _, exists := runtimeBundleFactory[id]; exists {
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	if factory != nil {
		bundleFactories[id] = factory
	}
	if runtimeFactory != nil {
		runtimeBundleFactory[id] = runtimeFactory
	}
}

func registerBundle(id string, factory BundleFactory, allowSameFactory bool) {
	if factory == nil {
		panic("core: Register called with nil factory")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		panic("core: Register called with empty ID")
	}
	bundleMu.Lock()
	defer bundleMu.Unlock()
	if existing, exists := bundleFactories[id]; exists {
		if allowSameFactory && reflect.ValueOf(existing).Pointer() == reflect.ValueOf(factory).Pointer() {
			return
		}
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	if _, exists := runtimeBundleFactory[id]; exists {
		panic(fmt.Sprintf("core: duplicate bundle ID %q", id))
	}
	bundleFactories[id] = factory
}

// Lookup returns the factory registered for the exact ID.
func Lookup(id string) (BundleFactory, bool) {
	bundleMu.RLock()
	f, ok := bundleFactories[id]
	runtimeFactory, runtimeOK := runtimeBundleFactory[id]
	bundleMu.RUnlock()
	if ok {
		return f, true
	}
	if runtimeOK {
		return func(opts map[string]string) Bundle {
			return bundleFromRuntime(runtimeFactory(opts))
		}, true
	}
	return nil, false
}

// RegisteredBundles returns bundles registered by the packages linked into the
// current process, ordered by stable bundle ID. It snapshots the factories
// before invoking them so registry access is not held during construction.
func RegisteredBundles() []Bundle {
	bundleMu.RLock()
	ids := make([]string, 0, len(bundleFactories)+len(runtimeBundleFactory))
	for id := range bundleFactories {
		ids = append(ids, id)
	}
	for id := range runtimeBundleFactory {
		if _, exists := bundleFactories[id]; !exists {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	type factoryEntry struct {
		bundle  BundleFactory
		runtime RuntimeBundleFactory
	}
	factories := make([]factoryEntry, len(ids))
	for i, id := range ids {
		factories[i] = factoryEntry{bundle: bundleFactories[id], runtime: runtimeBundleFactory[id]}
	}
	bundleMu.RUnlock()

	out := make([]Bundle, 0, len(factories))
	for _, factory := range factories {
		if factory.bundle != nil {
			out = append(out, factory.bundle(nil))
			continue
		}
		out = append(out, bundleFromRuntime(factory.runtime(nil)))
	}
	return out
}

func bundleFromRuntime(runtime RuntimeBundle) Bundle {
	var wrapPipeline func(map[string]any, action.AnyAction) (action.AnyAction, error)
	if len(runtime.PipelineWrappers) > 0 {
		wrappers := slices.Clone(runtime.PipelineWrappers)
		wrapPipeline = func(meta map[string]any, inner action.AnyAction) (action.AnyAction, error) {
			for _, wrap := range wrappers {
				if wrap == nil {
					continue
				}
				wrapped, err := wrap(meta, inner)
				if err != nil {
					return nil, err
				}
				if wrapped != nil {
					inner = wrapped
				}
			}
			return inner, nil
		}
	}
	events := make([]EventSpec, len(runtime.EventSpecs))
	for i, event := range runtime.EventSpecs {
		events[i] = EventSpec{
			Name: event.Name, Subject: event.Subject,
			Description: event.Description, PayloadType: event.PayloadType,
		}
	}
	return Bundle{
		ID: runtime.ID, Alias: runtime.Alias, Libraries: runtime.Libraries,
		Hooks: runtime.Hooks, FileResolvers: runtime.FileResolvers,
		ArgSchemas: runtime.ArgSchemas, Events: events, WrapPipeline: wrapPipeline,
		Shutdowns: runtime.Shutdowns, ServiceProviders: runtime.ServiceProviders,
		RequiredServices: runtime.RequiredServices, RequiredServiceTypes: runtime.RequiredServiceTypes,
	}
}

// RuntimeBundleFromBundle extracts the source-free runtime subset of a full
// Bundle for generated executables that mount external bundles without a
// native RuntimeBundle constructor. Compile-time contributions (directives,
// modifiers, primaries, operators, materializers, advice, fixtures, and source
// modules) are deliberately dropped so the generated binary cannot retain the
// Flow parser through a bundle value.
func RuntimeBundleFromBundle(b Bundle) RuntimeBundle {
	runtime := RuntimeBundle{
		ID:                   b.ID,
		Alias:                b.Alias,
		Libraries:            b.Libraries,
		Hooks:                b.Hooks,
		FileResolvers:        b.FileResolvers,
		ArgSchemas:           make(map[string][]ArgFieldSpec, len(b.ArgSchemas)),
		Shutdowns:            b.Shutdowns,
		ServiceProviders:     b.ServiceProviders,
		RequiredServices:     b.RequiredServices,
		RequiredServiceTypes: b.RequiredServiceTypes,
	}
	for name, fields := range b.ArgSchemas {
		runtime.ArgSchemas[mountedCapabilityName(name, b.Alias)] = slices.Clone(fields)
	}
	for _, event := range b.Events {
		runtime.EventSpecs = append(runtime.EventSpecs, MountedEventSpec{
			Name:        mountedCapabilityName(event.Name, b.Alias),
			Subject:     event.Subject,
			BundleID:    b.ID,
			Description: event.Description,
			PayloadType: event.PayloadType,
		})
	}
	if b.WrapPipeline != nil {
		runtime.PipelineWrappers = []PipelineWrapFunc{b.WrapPipeline}
	}
	return runtime
}

func (b Bundle) AllSelfTests() []SelfTestSection {
	sections := []SelfTestSection{}
	if b.SelfTest != nil {
		sections = append(sections, b.SelfTest()...)
	}

	fixtureFeatures := discoverFixtures(b.ID, b.Fixtures)
	if len(fixtureFeatures) == 0 {
		return sections
	}

	for i := range sections {
		if sections[i].Name == b.ID {
			sections[i].Features = append(sections[i].Features, fixtureFeatures...)
			return sections
		}
	}
	return append(sections, SelfTestSection{Name: b.ID, Features: fixtureFeatures})
}

func discoverFixtures(bundleID string, fsys fs.FS) []SelfTestFeature {
	if fsys == nil {
		return nil
	}

	var candidates []string
	walkErr := fs.WalkDir(fsys, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err // let WalkDir report it
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(p, ".nflow") {
			return nil
		}
		candidates = append(candidates, p)
		return nil
	})
	if walkErr != nil {
		return []SelfTestFeature{{
			Name:           "fixture discovery failed",
			DiscoveryError: walkErr.Error(),
			Source:         bundleID,
		}}
	}

	sort.Strings(candidates)
	fixtureFiles := make(map[string]map[string]string, len(candidates))
	includedPaths := make(map[string]struct{})
	for _, p := range candidates {
		files, included := readFixtureFiles(fsys, bundleID, p)
		fixtureFiles[p] = files
		for includedPath := range included {
			includedPaths[includedPath] = struct{}{}
		}
	}

	paths := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if isFixtureCompanionPath(fsys, p) || isFlatFixtureCompanionPath(p, candidates) {
			continue
		}
		if _, included := includedPaths[p]; included {
			continue
		}
		paths = append(paths, p)
	}

	features := make([]SelfTestFeature, 0, len(paths))
	for _, p := range paths {
		source := path.Join(bundleID, p)
		content, err := fs.ReadFile(fsys, p)
		if err != nil {
			features = append(features, SelfTestFeature{
				Name:   path.Base(p),
				Skip:   "fixture read failed: " + err.Error(),
				Source: source,
			})
			continue
		}
		features = append(features, SelfTestFeature{
			Name:               fixtureName(p, string(content)),
			DSL:                string(content),
			Files:              fixtureFiles[p],
			SyntaxOnly:         fixtureSyntaxOnly(string(content)),
			ExpectCompileError: fixtureExpectedCompileError(string(content)),
			Source:             source,
		})
	}
	return features
}

func fixtureSyntaxOnly(source string) bool {
	for line := range strings.SplitSeq(source, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "# @syntax-only") {
			return true
		}
	}
	return false
}

func fixtureExpectedCompileError(source string) string {
	const prefix = "# @expect-compile-error "
	for line := range strings.SplitSeq(source, "\n") {
		if expected, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			return strings.TrimSpace(expected)
		}
	}
	return ""
}

// isFixtureCompanionPath reports whether p is nested beneath the companion
// directory of another fixture. Included child flows belong to their parent
// example and must not also run as standalone self-tests.
func isFixtureCompanionPath(fsys fs.FS, p string) bool {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		info, err := fs.Stat(fsys, dir+".nflow")
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// isFlatFixtureCompanionPath reports whether p is a flattened sidecar flow,
// encoded as <fixture-stem>--<relative-path>.nflow beside its parent fixture.
func isFlatFixtureCompanionPath(p string, candidates []string) bool {
	name := path.Base(p)
	for _, candidate := range candidates {
		if candidate == p || path.Dir(candidate) != path.Dir(p) {
			continue
		}
		stem := strings.TrimSuffix(path.Base(candidate), ".nflow")
		if strings.HasPrefix(name, stem+"--") {
			return true
		}
	}
	return false
}

// readFixtureFiles loads a fixture's companion files and local relative include
// tree. Companion data remains relative to the temporary working directory;
// included flows are staged at their original bundle paths so their own relative
// includes resolve from the correct directory.
func readFixtureFiles(fsys fs.FS, bundleID, fixturePath string) (companionFiles map[string]string, includedPaths map[string]struct{}) {
	companionFiles = readFixtureCompanionFiles(fsys, fixturePath)
	includedFiles, includedPaths := readFixtureIncludeTree(fsys, fixturePath, companionFiles)
	if len(includedFiles) > 0 && companionFiles == nil {
		companionFiles = make(map[string]string, len(includedFiles)+1)
	}
	if len(includedPaths) > 0 {
		if content, err := fs.ReadFile(fsys, fixturePath); err == nil {
			includedFiles[fixturePath] = string(content)
		}
	}
	for sourcePath, content := range includedFiles {
		companionFiles[path.Join(bundleID, sourcePath)] = content
	}
	return companionFiles, includedPaths
}

// readFixtureCompanionFiles loads files from either the legacy per-fixture
// directory or flat files named <fixture-stem>--<relative-path>. For example,
// read.nflow can use read--input.json, exposed as input.json.
func readFixtureCompanionFiles(fsys fs.FS, fixturePath string) map[string]string {
	files := make(map[string]string)
	legacyDir := strings.TrimSuffix(fixturePath, ".nflow")
	if info, err := fs.Stat(fsys, legacyDir); err == nil && info.IsDir() {
		walkErr := fs.WalkDir(fsys, legacyDir, func(p string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			rel := strings.TrimPrefix(p, legacyDir+"/")
			if !fs.ValidPath(rel) {
				return fs.ErrInvalid
			}
			content, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			files[rel] = string(content)
			return nil
		})
		if walkErr != nil {
			return nil
		}
	}

	parent := path.Dir(fixturePath)
	prefix := path.Base(strings.TrimSuffix(fixturePath, ".nflow")) + "--"
	entries, err := fs.ReadDir(fsys, parent)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
				continue
			}
			encoded := strings.TrimPrefix(entry.Name(), prefix)
			rel := strings.ReplaceAll(encoded, "--", "/")
			if !fs.ValidPath(rel) {
				continue
			}
			content, err := fs.ReadFile(fsys, path.Join(parent, entry.Name()))
			if err != nil {
				return nil
			}
			files[rel] = string(content)
		}
	}
	if len(files) == 0 {
		return nil
	}
	return files
}

func readFixtureIncludeTree(fsys fs.FS, fixturePath string, companionFiles map[string]string) (files map[string]string, includedPaths map[string]struct{}) {
	files = make(map[string]string)
	includedPaths = make(map[string]struct{})
	rootDir := path.Dir(fixturePath)
	pending := []string{fixturePath}
	visited := map[string]struct{}{fixturePath: {}}

	for len(pending) > 0 {
		sourcePath := pending[0]
		pending = pending[1:]
		source, err := fs.ReadFile(fsys, sourcePath)
		if err != nil {
			rel, ok := fixturePathRelativeTo(rootDir, sourcePath)
			if !ok {
				continue
			}
			companion, ok := companionFiles[rel]
			if !ok {
				continue
			}
			source = []byte(companion)
		}

		for line := range strings.SplitSeq(string(source), "\n") {
			target, ok := localFixtureIncludeTarget(line)
			if !ok {
				continue
			}
			targetPath := path.Clean(path.Join(path.Dir(sourcePath), target))
			if !fs.ValidPath(targetPath) {
				continue
			}
			content, err := fs.ReadFile(fsys, targetPath)
			if err != nil {
				rel, ok := fixturePathRelativeTo(rootDir, targetPath)
				if !ok {
					continue
				}
				companion, ok := companionFiles[rel]
				if !ok {
					continue
				}
				content = []byte(companion)
			}
			includedPaths[targetPath] = struct{}{}
			files[targetPath] = string(content)
			if _, seen := visited[targetPath]; !seen {
				visited[targetPath] = struct{}{}
				pending = append(pending, targetPath)
			}
		}
	}

	return files, includedPaths
}

func localFixtureIncludeTarget(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	rest, ok := strings.CutPrefix(trimmed, "@include")
	if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
		return "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" {
		return "", false
	}

	var target string
	if rest[0] == '"' || rest[0] == '\'' || rest[0] == '`' {
		end := strings.IndexByte(rest[1:], rest[0])
		if end < 0 {
			return "", false
		}
		target = rest[1 : end+1]
	} else {
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return "", false
		}
		target = fields[0]
	}
	target = strings.ReplaceAll(target, "\\", "/")
	if target == "" || strings.Contains(target, ":") || path.IsAbs(target) {
		return "", false
	}
	return target, true
}

func fixturePathRelativeTo(rootDir, targetPath string) (string, bool) {
	targetPath = path.Clean(targetPath)
	if rootDir == "." {
		return targetPath, fs.ValidPath(targetPath)
	}
	rootDir = path.Clean(rootDir)
	prefix := rootDir + "/"
	if !strings.HasPrefix(targetPath, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(targetPath, prefix)
	return rel, fs.ValidPath(rel)
}

func fixtureName(fixturePath, source string) string {
	for line := range strings.SplitSeq(source, "\n") {
		trimmed := strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(trimmed, "@description")
		if !ok {
			continue
		}
		if name := strings.Trim(strings.TrimSpace(rest), `"'`); name != "" {
			return name
		}
	}
	return strings.TrimSuffix(path.Base(fixturePath), ".nflow")
}
