package compiler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/flowruntime"
	"github.com/nexssp/flow/internal/maputil"
)

// SymbolNamespace groups compile-time symbolic values that .nflow programs
// reference as `<namespace>.<name>`. Bundles attach namespaces to one build's
// compile options; RegisterNamespace is reserved for process-global symbols.
// Unquoted names in ordinary data positions are expressions, with validity
// determined by the available expression scope.
type SymbolNamespace = flowruntime.SymbolNamespace

type TypedSymbolValue = flowruntime.TypedSymbolValue

var (
	symbolRegistryMu     sync.RWMutex
	symbolRegistry       = make(map[string]SymbolNamespace)
	symbolNamespaceNames []string
	symbolRuntimeValues  = make(map[string]any)
)

// RegisterNamespace adds a symbolic namespace. Registering an existing name
// panics; use ReplaceNamespace when replacement is intentional. The Symbols
// map is copied, so the caller retains ownership of the original.
func RegisterNamespace(ns SymbolNamespace) {
	if ns.Name == "" || len(ns.Symbols) == 0 {
		return
	}
	if err := registerNamespacesChecked([]symbolNamespaceRegistration{{namespace: ns}}); err != nil {
		panic(err)
	}
}

// ReplaceNamespace explicitly replaces a symbolic namespace. The Symbols map
// is copied, so the caller retains ownership of the original.
func ReplaceNamespace(ns SymbolNamespace) {
	if ns.Name == "" || len(ns.Symbols) == 0 {
		return
	}
	cp := cloneSymbolNamespace(ns)
	symbolRegistryMu.Lock()
	symbolRegistry[ns.Name] = cp
	rebuildNamespaceNamesLocked()
	symbolRegistryMu.Unlock()
}

type symbolNamespaceRegistration struct {
	bundleID  string
	namespace SymbolNamespace
}

// registerNamespacesChecked validates the complete batch before changing the
// registry, so collisions never leave partially registered namespaces.
func registerNamespacesChecked(registrations []symbolNamespaceRegistration) error {
	prepared := make([]symbolNamespaceRegistration, 0, len(registrations))
	owners := make(map[string]string, len(registrations))
	for _, registration := range registrations {
		ns := registration.namespace
		if ns.Name == "" || len(ns.Symbols) == 0 {
			continue
		}
		if previous, exists := owners[ns.Name]; exists {
			return fmt.Errorf("duplicate symbol namespace %q in %s and %s", ns.Name, previous, registration.bundleID)
		}
		owners[ns.Name] = registration.bundleID
		prepared = append(prepared, symbolNamespaceRegistration{
			bundleID:  registration.bundleID,
			namespace: cloneSymbolNamespace(ns),
		})
	}

	symbolRegistryMu.Lock()
	defer symbolRegistryMu.Unlock()
	for _, registration := range prepared {
		if _, exists := symbolRegistry[registration.namespace.Name]; exists {
			if registration.bundleID == "" {
				return fmt.Errorf("symbol namespace %q is already registered", registration.namespace.Name)
			}
			return fmt.Errorf("bundle %q: symbol namespace %q is already registered", registration.bundleID, registration.namespace.Name)
		}
	}
	for _, registration := range prepared {
		ns := registration.namespace
		symbolRegistry[ns.Name] = ns
	}
	rebuildNamespaceNamesLocked()
	return nil
}

func rebuildNamespaceNamesLocked() {
	names := make([]string, 0, len(symbolRegistry))
	runtimeValues := make(map[string]any, len(symbolRegistry))
	for name := range symbolRegistry {
		names = append(names, name)
	}
	slices.Sort(names)
	symbolNamespaceNames = names
	for name, ns := range symbolRegistry {
		runtimeValues[name] = RuntimeSymbolValue(ns.Symbols)
	}
	symbolRuntimeValues = runtimeValues
}

func cloneSymbolNamespace(ns SymbolNamespace) SymbolNamespace {
	cp := make(map[string]any, len(ns.Symbols))
	maps.Copy(cp, ns.Symbols)
	return SymbolNamespace{Name: ns.Name, Symbols: cp}
}

// LookupSymbol looks up `<namespace>.<name>` in the global registry. The bool
// result lets callers distinguish a missing symbol from a registered nil value.
func LookupSymbol(namespace, name string) (any, bool) {
	symbolRegistryMu.RLock()
	defer symbolRegistryMu.RUnlock()
	ns, ok := symbolRegistry[namespace]
	if !ok {
		return nil, false
	}
	value, ok := ns.Symbols[name]
	return value, ok
}

// Namespaces returns a copy of every registered namespace, sorted by name.
// Callers cannot mutate the registry through the result.
func Namespaces() []SymbolNamespace {
	symbolRegistryMu.RLock()
	defer symbolRegistryMu.RUnlock()
	out := make([]SymbolNamespace, 0, len(symbolRegistry))
	for _, ns := range symbolRegistry {
		cp := make(map[string]any, len(ns.Symbols))
		maps.Copy(cp, ns.Symbols)
		out = append(out, SymbolNamespace{Name: ns.Name, Symbols: cp})
	}
	slices.SortFunc(out, func(a, b SymbolNamespace) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// NamespaceNames returns the registered namespace names, sorted by name.
// Unlike Namespaces, it does not copy each namespace's symbol map.
func NamespaceNames() []string {
	symbolRegistryMu.RLock()
	names := slices.Clone(symbolNamespaceNames)
	symbolRegistryMu.RUnlock()
	return names
}

// HasNamespace reports whether name is a registered global symbol namespace.
func HasNamespace(name string) bool {
	symbolRegistryMu.RLock()
	_, exists := symbolRegistry[name]
	symbolRegistryMu.RUnlock()
	return exists
}

// WithSymbolNamespaces returns a fresh environment with every registered
// namespace bound under its name. Caller-supplied keys win on collision.
// Namespace maps are shared read-only; do not mutate them.
func WithSymbolNamespaces(env map[string]any) map[string]any {
	symbolRegistryMu.RLock()
	defer symbolRegistryMu.RUnlock()

	out := make(map[string]any, len(env)+len(symbolRegistry))
	maps.Copy(out, env)
	for name, value := range symbolRuntimeValues {
		if _, exists := out[name]; exists {
			continue
		}
		out[name] = value
	}
	return out
}

var (
	bundleSymbolsKey = xctx.NewKey[map[string]SymbolNamespace]("flow.bundle_symbols")
	localSymbolsKey  = xctx.NewKey[map[string]SymbolNamespace]("flow.local_symbols")
)

func withBundleSymbols(ctx context.Context, syms map[string]SymbolNamespace) context.Context {
	if ctx == nil || len(syms) == 0 {
		return ctx
	}
	return bundleSymbolsKey.With(ctx, syms)
}

// WithBundleSymbolsFromOptions installs the bundle namespaces carried by opts
// on a runtime context. Runner execution uses this after compilation so runtime
// expressions see the same build-scoped symbols as the compiler.
func WithBundleSymbolsFromOptions(ctx context.Context, opts []CompileOption) context.Context {
	return withBundleSymbols(ctx, applyCompileOptions(opts).bundleSymbols)
}

func bundleSymbolsFromContext(ctx context.Context) map[string]SymbolNamespace {
	if ctx == nil {
		return nil
	}
	syms, _ := bundleSymbolsKey.From(ctx)
	return syms
}

func compileSymbolNamespaces(ctx context.Context, localSymbols map[string]SymbolNamespace) map[string]SymbolNamespace {
	bundleSymbols := bundleSymbolsFromContext(ctx)
	if len(bundleSymbols) == 0 {
		return localSymbols
	}
	syms := make(map[string]SymbolNamespace, len(bundleSymbols)+len(localSymbols))
	maps.Copy(syms, bundleSymbols)
	maps.Copy(syms, localSymbols)
	return syms
}

// WithLocalSymbols installs file-local symbol namespaces for one
// compilation. Program source reaches this through the compiler after
// preprocessing; the process-global registry is never touched by source.
func WithLocalSymbols(ctx context.Context, syms map[string]SymbolNamespace) context.Context {
	return localSymbolsKey.With(ctx, syms)
}

// LocalSymbolsFrom returns the file-local namespaces installed on ctx.
func LocalSymbolsFrom(ctx context.Context) map[string]SymbolNamespace {
	syms, _ := localSymbolsKey.From(ctx)
	return syms
}

// SymbolsFromMeta returns the file-local symbol namespaces carried by compile
// metadata. A missing or malformed value is treated as no local symbols.
func SymbolsFromMeta(meta map[string]any) map[string]SymbolNamespace {
	return symbolsFromMeta(meta, make(map[*PreparedSource]map[string]SymbolNamespace))
}

func symbolsFromMeta(meta map[string]any, cache map[*PreparedSource]map[string]SymbolNamespace) map[string]SymbolNamespace {
	local, _ := meta["symbols"].(map[string]SymbolNamespace)
	imported := SourceImports(meta)
	if len(imported) == 0 {
		return local
	}
	symbols := make(map[string]SymbolNamespace, len(local)+len(imported))
	maps.Copy(symbols, local)
	for _, module := range imported {
		if module.Source == nil {
			continue
		}
		child, ok := cache[module.Source]
		if !ok {
			child = symbolsFromMeta(module.Source.MetadataReadOnly(), cache)
			cache[module.Source] = child
		}
		members := make(map[string]any)
		for name, ns := range child {
			members[name] = ns.Symbols
		}
		symbols[module.Namespace] = SymbolNamespace{Name: module.Namespace, Symbols: members}
	}
	return symbols
}

// ResolveSymbolValue resolves a symbol reference and returns its native runtime
// value. Explicit type metadata is unwrapped for compatibility with existing
// consumers.
func ResolveSymbolValue(meta map[string]any, reference string) (any, bool) {
	return resolveSymbolValue(context.Background(), meta, reference)
}

// ResolveSymbolValueContext resolves a symbol reference with ctx and returns
// its native runtime value.
func ResolveSymbolValueContext(ctx context.Context, meta map[string]any, reference string) (any, bool) {
	return resolveSymbolValue(ctx, meta, reference)
}

func resolveSymbolValue(ctx context.Context, meta map[string]any, reference string) (any, bool) {
	value, ok := resolveSymbolDeclaration(ctx, meta, reference)
	if !ok {
		return nil, false
	}
	return RuntimeSymbolValue(value), true
}

// ResolveSymbolDeclaration preserves an explicit TypedSymbolValue wrapper for
// compile-time use sites that must check the declared type.
func ResolveSymbolDeclaration(meta map[string]any, reference string) (any, bool) {
	return resolveSymbolDeclaration(context.Background(), meta, reference)
}

func resolveSymbolDeclaration(ctx context.Context, meta map[string]any, reference string) (any, bool) {
	namespace, member, ok := strings.Cut(reference, ".")
	if !ok || namespace == "" || member == "" {
		return nil, false
	}
	if local, exists := SymbolsFromMeta(meta)[namespace]; exists {
		return maputil.LookupPath(local.Symbols, member)
	}
	if bundle, exists := bundleSymbolsFromContext(ctx)[namespace]; exists {
		return maputil.LookupPath(bundle.Symbols, member)
	}
	return LookupSymbol(namespace, member)
}

// RuntimeSymbolValue unwraps typed compile-time values for Flow expressions and
// action payloads. Composite values are copied recursively.
func RuntimeSymbolValue(value any) any {
	switch value := value.(type) {
	case TypedSymbolValue:
		return RuntimeSymbolValue(value.Value)
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = RuntimeSymbolValue(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = RuntimeSymbolValue(item)
		}
		return out
	default:
		return value
	}
}

// MergeSymbolNamespaces returns a fresh environment containing registered
// global namespaces, then build-scoped namespaces, then file-local namespaces,
// and finally the caller's env. Each later scope overrides an earlier one.
func MergeSymbolNamespaces(ctx context.Context, env map[string]any) map[string]any {
	bundle := bundleSymbolsFromContext(ctx)
	local := LocalSymbolsFrom(ctx)
	symbolRegistryMu.RLock()
	out := make(map[string]any, len(env)+len(symbolRegistry)+len(bundle)+len(local))
	maps.Copy(out, symbolRuntimeValues)
	symbolRegistryMu.RUnlock()
	for name, ns := range bundle {
		out[name] = RuntimeSymbolValue(ns.Symbols)
	}
	for name, ns := range local {
		out[name] = RuntimeSymbolValue(ns.Symbols)
	}
	maps.Copy(out, env)
	return mergeExpressionScope(ctx, out)
}
