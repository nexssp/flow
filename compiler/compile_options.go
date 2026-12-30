package compiler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
)

type AtomAdviseFunc func(atom *Atom, builder *action.Builder[any, any]) error

type PipelineWrapFunc func(meta map[string]any, inner action.AnyAction) (action.AnyAction, error)

// ASTValidateFunc validates the parsed tree using the source's compile metadata.
// It runs during compilation, before the AST is lowered into runtime actions.
type ASTValidateFunc func(ast Expr, meta map[string]any) error

// ASTContextValidateFunc validates a parsed tree using the execution context
// and source compile metadata. It runs during compilation, before lowering.
type ASTContextValidateFunc func(ctx context.Context, ast Expr, meta map[string]any) error

// AtomValueNormalizeFunc adjusts an atom's parsed values before bare runtime
// values are compiled as expressions.
type AtomValueNormalizeFunc func(atom *Atom)

// OnPreprocessFunc is the compile-time hook fired between Preprocess
// and Parse. BundleConfig wires it from Bundle.OnPreprocess.
type OnPreprocessFunc func(meta map[string]any) PreprocessContributions

type compileConfig struct {
	advisors                       []AtomAdviseFunc
	wrappers                       []PipelineWrapFunc
	generatedSafeAdvisorCount      int
	generatedUnsupportedTransforms []string
	expressionCompiler             ExpressionCompiler
	typedExpressionChecker         TypedSourceExpressionChecker
	validators                     []ASTValidateFunc
	contextValidators              []ASTContextValidateFunc
	atomValueNormalizers           []AtomValueNormalizeFunc
	onPreprocess                   []OnPreprocessFunc
	scopeInheritors                []ScopeInheritFunc
	declarationResolvers           map[string]DeclarationResolver
	config                         map[string]string
	configCLI                      map[string][]string
	cliArgs                        []string
	argSchemas                     map[string][]ArgFieldSpec
	eventSpecs                     []MountedEventSpec
	lineMods                       []LineLookup
	bundleSources                  *bundleSourceLoader
	bundleSymbols                  map[string]SymbolNamespace
	actionGraph                    bool
	actionIntrospection            bool
	typeMode                       string
	typeModeErr                    error
	preserveCLIReferences          bool
}

type CompileOption func(*compileConfig)

// ValidateGeneratedBareActionOptions rejects compile-time transformations that
// cannot be represented by the generated bare-action Kernel graph. Advisors
// must be explicitly classified by their bundles or by a dedicated safe option,
// and preprocessing may not add wrappers without approval. Parser primaries are
// allowed: they only affect parsing, and generated lowering rejects any AST node
// type it cannot faithfully reproduce. This keeps unused primaries from external
// bundles (for example language-runner syntax) from blocking unrelated flows.
func ValidateGeneratedBareActionOptions(opts []CompileOption, contributions PreprocessContributions) error {
	const embeddedBuildHint = "; use nflow build --embedded"
	base := applyCompileOptions(opts)
	if len(base.generatedUnsupportedTransforms) != 0 {
		return fmt.Errorf("precompiled build cannot preserve compiler transformations from bundle(s): %s%s", strings.Join(base.generatedUnsupportedTransforms, ", "), embeddedBuildHint)
	}
	if len(base.advisors) != base.generatedSafeAdvisorCount {
		return errors.New("precompiled build cannot preserve unclassified atom advisers; mark a bundle safe only if its adviser is inert for bare actions" + embeddedBuildHint)
	}

	combinedOpts := make([]CompileOption, 0, len(opts)+len(contributions.CompileOpts))
	combinedOpts = append(combinedOpts, opts...)
	combinedOpts = append(combinedOpts, contributions.CompileOpts...)
	combined := applyCompileOptions(combinedOpts)
	if len(combined.advisors) != len(base.advisors) && len(combined.advisors) != combined.generatedSafeAdvisorCount {
		return errors.New("precompiled build cannot preserve atom advisers contributed during preprocessing" + embeddedBuildHint)
	}
	if len(combined.advisors) != combined.generatedSafeAdvisorCount {
		return errors.New("precompiled build cannot preserve unclassified atom advisers contributed during preprocessing" + embeddedBuildHint)
	}
	if len(combined.wrappers) != len(base.wrappers) {
		return errors.New("precompiled build cannot preserve pipeline wrappers contributed during preprocessing" + embeddedBuildHint)
	}
	return nil
}

// WrapGeneratedProgram applies the configured Kernel pipeline wrappers once to
// an already-generated action graph. It does not parse Flow or lower an AST.
func WrapGeneratedProgram(program action.AnyAction, meta map[string]any, opts ...CompileOption) (action.AnyAction, error) {
	if program == nil {
		return nil, errors.New("compiler: generated Kernel program is nil")
	}
	for _, wrap := range applyCompileOptions(opts).wrappers {
		if wrap == nil {
			continue
		}
		wrapped, err := wrap(meta, program)
		if err != nil {
			return nil, err
		}
		if wrapped != nil {
			program = wrapped
		}
	}
	return program, nil
}

func withGeneratedBareActionPolicy(unsafeTransforms []string) CompileOption {
	return func(c *compileConfig) {
		c.generatedSafeAdvisorCount = len(c.advisors)
		c.generatedUnsupportedTransforms = append([]string(nil), unsafeTransforms...)
	}
}

// WithASTValidators installs compile-time validators contributed by extensions.
func WithASTValidators(fns ...ASTValidateFunc) CompileOption {
	return func(c *compileConfig) {
		c.validators = append(c.validators, fns...)
	}
}

// WithASTContextValidators installs compile-time validators that need the
// current execution context. Existing ASTValidateFunc contracts remain intact.
func WithASTContextValidators(fns ...ASTContextValidateFunc) CompileOption {
	return func(c *compileConfig) {
		c.contextValidators = append(c.contextValidators, fns...)
	}
}

// WithAtomValueNormalizers installs extension hooks that preserve or adjust
// values with extension-specific static meaning before expression conversion.
func WithAtomValueNormalizers(fns ...AtomValueNormalizeFunc) CompileOption {
	return func(c *compileConfig) {
		c.atomValueNormalizers = append(c.atomValueNormalizers, fns...)
	}
}

// WithActionGraph asks CompileAction to return an AST-derived Flow lowering
// plan in CompileRes.ActionGraph; it does not inspect the built Kernel action.
// Use WithActionIntrospection for the latter. This option is opt-in so ordinary
// compilation does not allocate plan nodes or edges.
func WithActionGraph() CompileOption {
	return func(c *compileConfig) {
		c.actionGraph = true
	}
}

// WithActionIntrospection opts into recording Kernel action composition while
// the program is built. Ordinary compilation does not retain child references.
func WithActionIntrospection() CompileOption {
	return func(c *compileConfig) {
		c.actionIntrospection = true
	}
}

func WithArgSchemas(schemas map[string][]ArgFieldSpec) CompileOption {
	return func(c *compileConfig) {
		if len(schemas) == 0 {
			return
		}
		if c.argSchemas == nil {
			c.argSchemas = make(map[string][]ArgFieldSpec, len(schemas))
		}
		maps.Copy(c.argSchemas, schemas)
	}
}

// WithDeclarationResolvers installs extension-owned declaration-name lookups.
func WithDeclarationResolvers(resolvers map[string]DeclarationResolver) CompileOption {
	return func(c *compileConfig) {
		if len(resolvers) == 0 {
			return
		}
		if c.declarationResolvers == nil {
			c.declarationResolvers = make(map[string]DeclarationResolver, len(resolvers))
		}
		maps.Copy(c.declarationResolvers, resolvers)
	}
}

// WithEventSpecs installs mounted event descriptors for source directives and
// materializers during compilation.
func WithEventSpecs(specs []MountedEventSpec) CompileOption {
	return func(c *compileConfig) {
		c.eventSpecs = append([]MountedEventSpec(nil), specs...)
	}
}

func WithAtomAdvisors(fns ...AtomAdviseFunc) CompileOption {
	return func(c *compileConfig) {
		c.advisors = append(c.advisors, fns...)
	}
}

// WithPrecompiledSafeAtomAdvisors installs advisers that only add compile-time
// checks and have no effect on the generated bare-action graph. Use it only when
// the generated builder independently rejects or preserves every relevant
// construct that the adviser inspects.
func WithPrecompiledSafeAtomAdvisors(fns ...AtomAdviseFunc) CompileOption {
	return func(c *compileConfig) {
		for _, fn := range fns {
			if fn == nil {
				continue
			}
			c.advisors = append(c.advisors, fn)
			c.generatedSafeAdvisorCount++
		}
	}
}

func WithPipelineWrappers(fns ...PipelineWrapFunc) CompileOption {
	return func(c *compileConfig) {
		c.wrappers = append(c.wrappers, fns...)
	}
}

// WithExpressionCompiler installs a source-local compiler for expressions
// lowered as part of this compilation.
func WithExpressionCompiler(expressionCompiler ExpressionCompiler) CompileOption {
	return func(c *compileConfig) {
		if expressionCompiler != nil {
			c.expressionCompiler = expressionCompiler
		}
	}
}

// WithTypedExpressionChecker lets an expression extension check source
// predicates against the static input and binding types during AST analysis.
func WithTypedExpressionChecker(checker TypedSourceExpressionChecker) CompileOption {
	return func(c *compileConfig) {
		if checker != nil {
			c.typedExpressionChecker = checker
		}
	}
}

func WithOnPreprocess(fns ...OnPreprocessFunc) CompileOption {
	return func(c *compileConfig) {
		c.onPreprocess = append(c.onPreprocess, fns...)
	}
}

// WithScopeInheritors installs extension callbacks used to seed child
// compilation metadata before child directives are preprocessed.
func WithScopeInheritors(fns ...ScopeInheritFunc) CompileOption {
	return func(c *compileConfig) {
		c.scopeInheritors = append(c.scopeInheritors, fns...)
	}
}

// WithConfigMap carries the @config key→value map into the compile
// context. It is called by the config bundle's OnPreprocess hook after
// preprocessing has collected the source's @config directives. A nil
// map leaves any existing config untouched so an unrelated option (e.g.
// WithCLIArgs from the CLI) is not silently wiped by a later call.
func WithConfigMap(cfg map[string]string) CompileOption {
	return func(c *compileConfig) {
		if cfg != nil {
			c.config = cfg
		}
	}
}

// WithConfigCLI records the `:cli` aliases attached to @config keys. When
// CLI args are present, matching flags override the declared config defaults.
// Later occurrences of an alias win, matching transport/tcli's last-value rule.
func WithConfigCLI(flags map[string][]string) CompileOption {
	return func(c *compileConfig) {
		if len(flags) == 0 {
			return
		}
		c.configCLI = flags
		if len(c.cliArgs) == 0 {
			return
		}
		if c.config == nil {
			c.config = make(map[string]string)
		} else {
			copied := make(map[string]string, len(c.config))
			maps.Copy(copied, c.config)
			c.config = copied
		}
		for key, aliases := range flags {
			candidates := append([]string{key}, aliases...)
			for _, arg := range c.cliArgs {
				for _, alias := range candidates {
					if alias == "" {
						continue
					}
					if arg == "--"+alias || arg == "-"+alias {
						if defaultValue := c.config[key]; defaultValue == "true" || defaultValue == "false" {
							c.config[key] = "true"
						}
						continue
					}
					if value, ok := strings.CutPrefix(arg, "--"+alias+"="); ok {
						c.config[key] = value
						continue
					}
					if value, ok := strings.CutPrefix(arg, "-"+alias+"="); ok {
						c.config[key] = value
					}
				}
			}
		}
	}
}

// WithPreservedCLIReferences keeps @config, @flag, and @arg values in the
// parsed AST instead of resolving them while building the source action.
// Precompiled builds use it to lower those references against their static
// configuration and generated CLI surface.
func WithPreservedCLIReferences() CompileOption {
	return func(c *compileConfig) {
		c.preserveCLIReferences = true
	}
}

var preserveCLIReferencesKey = xctx.NewKey[bool]("flow.compile.preserve-cli-references")

func preservesCLIReferences(ctx context.Context) bool {
	preserved, _ := preserveCLIReferencesKey.From(ctx)
	return preserved
}

// WithPreservedCLIReferencesContext marks a compile context whose AST must keep
// @config, @flag, and @arg references for generated lowering.
func WithPreservedCLIReferencesContext(ctx context.Context) context.Context {
	return preserveCLIReferencesKey.With(ctx, true)
}

// PreservesCLIReferences reports whether the compile context preserves CLI and
// config references for generated lowering.
func PreservesCLIReferences(ctx context.Context) bool {
	return ctx != nil && preservesCLIReferences(ctx)
}

// WithCLIArgs carries the raw command-line flags into the compile
// context so @flag.X references can be resolved and validated at
// compile time. A nil slice disables @flag validation, which is the
// right behavior for embedded runs and pure-compile tests that do not
// model a CLI invocation; an empty non-nil slice enables validation
// with zero known flags, so any @flag reference in the source is
// rejected.
func WithCLIArgs(args []string) CompileOption {
	return func(c *compileConfig) {
		if args != nil {
			c.cliArgs = args
		}
	}
}

// WithLineModifiers appends line-indexed modifier lookups. Multiple
// options accumulate; later lookups override earlier ones on the same
// modifier name. Extensions compose lookups this way — a pipeline's
// inherited policy is registered before nested @scope spans.
func WithLineModifiers(lookups ...LineLookup) CompileOption {
	return func(c *compileConfig) {
		for _, lk := range lookups {
			if lk.Fn != nil {
				c.lineMods = append(c.lineMods, lk)
			}
		}
	}
}

func withBundleSources(loader *bundleSourceLoader) CompileOption {
	return func(c *compileConfig) {
		c.bundleSources = loader
	}
}

func withBundleSymbolNamespaces(namespaces map[string]SymbolNamespace) CompileOption {
	return func(c *compileConfig) {
		if len(namespaces) == 0 {
			return
		}
		if c.bundleSymbols == nil {
			c.bundleSymbols = make(map[string]SymbolNamespace, len(namespaces))
		}
		maps.Copy(c.bundleSymbols, namespaces)
	}
}

// BundleConfig collects every extension point from a set of bundles into a
// single set of CompileOptions. Invalid or colliding bundle declarations panic;
// callers that need construction errors should use BundleConfigChecked.
func BundleConfig(bundles ...Bundle) []CompileOption {
	opts, err := BundleConfigChecked(bundles...)
	if err != nil {
		panic(fmt.Sprintf("compiler.BundleConfig: %v", err))
	}
	return opts
}

// BundleConfigChecked is BundleConfig with errors returned for invalid or
// colliding bundle declarations, including per-build symbolic namespaces.
func BundleConfigChecked(bundles ...Bundle) ([]CompileOption, error) {
	parts, err := validateBundleConfig(bundles)
	if err != nil {
		return nil, err
	}
	return bundleConfigCompileOptions(bundles, parts), nil
}

type bundleConfigParts struct {
	schemas              map[string][]ArgFieldSpec
	declarationResolvers map[string]DeclarationResolver
	eventSpecs           []MountedEventSpec
	bundleSymbols        map[string]SymbolNamespace
}

func validateBundleConfig(bundles []Bundle) (bundleConfigParts, error) {
	schemas, err := BundleArgumentSchemas(bundles...)
	if err != nil {
		return bundleConfigParts{}, err
	}
	declarationResolvers, err := BundleDeclarationResolvers(bundles...)
	if err != nil {
		return bundleConfigParts{}, err
	}
	if coverageErr := validateDeclarationResolverCoverage(schemas, declarationResolvers); coverageErr != nil {
		return bundleConfigParts{}, coverageErr
	}
	for i := range bundles {
		b := &bundles[i]
		if b.ValidateOptions == nil {
			continue
		}
		if validationErr := b.ValidateOptions(); validationErr != nil {
			return bundleConfigParts{}, fmt.Errorf("bundle %q options: %w", b.ID, validationErr)
		}
	}
	eventSpecs, err := BundleEventSpecs(bundles...)
	if err != nil {
		return bundleConfigParts{}, err
	}
	bundleSymbols, err := bundleSymbolNamespaces(bundles)
	if err != nil {
		return bundleConfigParts{}, err
	}
	return bundleConfigParts{
		schemas:              schemas,
		declarationResolvers: declarationResolvers,
		eventSpecs:           eventSpecs,
		bundleSymbols:        bundleSymbols,
	}, nil
}

func bundleConfigCompileOptions(bundles []Bundle, parts bundleConfigParts) []CompileOption {
	var (
		advisors              []AtomAdviseFunc
		wrappers              []PipelineWrapFunc
		onPre                 []OnPreprocessFunc
		inheritors            []ScopeInheritFunc
		unsupportedTransforms []string
	)
	for i := range bundles {
		b := &bundles[i]
		if b.AtomAdvise != nil {
			advisors = append(advisors, b.AtomAdvise)
		}
		if b.WrapPipeline != nil {
			wrappers = append(wrappers, b.WrapPipeline)
		}
		if (b.AtomAdvise != nil || b.WrapPipeline != nil) && !b.PrecompiledBareActionSafe {
			unsupportedTransforms = append(unsupportedTransforms, b.ID)
		}
		if b.OnPreprocess != nil {
			onPre = append(onPre, b.OnPreprocess)
		}
		if b.InheritScope != nil {
			inheritors = append(inheritors, b.InheritScope)
		}
	}

	opts := make([]CompileOption, 0, 9)
	if len(parts.bundleSymbols) > 0 {
		opts = append(opts, withBundleSymbolNamespaces(parts.bundleSymbols))
	}
	if len(advisors) > 0 {
		opts = append(opts, WithAtomAdvisors(advisors...))
	}
	if len(wrappers) > 0 {
		opts = append(opts, WithPipelineWrappers(wrappers...))
	}
	if len(onPre) > 0 {
		opts = append(opts, WithOnPreprocess(onPre...))
	}
	if len(inheritors) > 0 {
		opts = append(opts, WithScopeInheritors(inheritors...))
	}
	if len(parts.schemas) > 0 {
		opts = append(opts, WithArgSchemas(parts.schemas))
	}
	if len(parts.declarationResolvers) > 0 {
		opts = append(opts, WithDeclarationResolvers(parts.declarationResolvers))
	}
	if len(parts.eventSpecs) > 0 {
		opts = append(opts, WithEventSpecs(parts.eventSpecs))
	}
	if sourceLoader := newBundleSourceLoader(bundles); sourceLoader != nil {
		opts = append(opts, withBundleSources(sourceLoader))
	}
	opts = append(opts, withGeneratedBareActionPolicy(unsupportedTransforms))
	return opts
}

func bundleSymbolNamespaces(bundles []Bundle) (map[string]SymbolNamespace, error) {
	namespaces := make(map[string]SymbolNamespace)
	owners := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		for _, namespace := range bundle.Symbols {
			if namespace.Name == "" || len(namespace.Symbols) == 0 {
				continue
			}
			if previous, exists := owners[namespace.Name]; exists {
				return nil, fmt.Errorf("duplicate symbol namespace %q in bundle %q and bundle %q", namespace.Name, previous, bundle.ID)
			}
			owners[namespace.Name] = bundle.ID
			namespaces[namespace.Name] = cloneSymbolNamespace(namespace)
		}
	}
	return namespaces, nil
}

// BundleEventSpecs returns bundle-owned event descriptors under their mounted
// source names while retaining each canonical publisher subject.
func BundleEventSpecs(bundles ...Bundle) ([]MountedEventSpec, error) {
	mounted := make([]MountedEventSpec, 0)
	owners := make(map[string]string)
	subjectOwners := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		if err := validateBundleEvents(bundle.ID, bundle.Events); err != nil {
			return nil, err
		}
		if bundle.Alias != "" && !IsValidNamespaceQualifier(bundle.Alias) {
			return nil, fmt.Errorf("bundle %q: invalid @require namespace qualifier %q", bundle.ID, bundle.Alias)
		}
		for _, event := range bundle.Events {
			if previous, exists := subjectOwners[event.Subject]; exists {
				return nil, fmt.Errorf("duplicate event publisher subject %q in bundles %q and %q", event.Subject, previous, bundle.ID)
			}
			subjectOwners[event.Subject] = bundle.ID
			name := mountedCapabilityName(event.Name, bundle.Alias)
			if previous, exists := owners[name]; exists {
				return nil, fmt.Errorf("duplicate mounted event %q in bundles %q and %q", name, previous, bundle.ID)
			}
			owners[name] = bundle.ID
			mounted = append(mounted, MountedEventSpec{
				Name: name, Subject: event.Subject, BundleID: bundle.ID,
				Description: event.Description, PayloadType: event.PayloadType,
			})
		}
	}
	return mounted, nil
}

// BundleArgumentSchemas merges bundle schemas using the same namespace alias
// rewrite as mounted capabilities. Duplicate canonical schema names are errors.
func BundleArgumentSchemas(bundles ...Bundle) (map[string][]ArgFieldSpec, error) {
	schemas := make(map[string][]ArgFieldSpec)
	owners := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		if bundle.Alias != "" && !IsValidNamespaceQualifier(bundle.Alias) {
			return nil, fmt.Errorf("bundle %q: invalid @require namespace qualifier %q", bundle.ID, bundle.Alias)
		}
		if err := validateBundleArgumentSchemas(bundle); err != nil {
			return nil, err
		}
		for name, fields := range bundle.ArgSchemas {
			if !validQualifiedCapabilityName(name) {
				return nil, fmt.Errorf("bundle %q: argument schema %q must declare a canonical fully-qualified name", bundle.ID, name)
			}
			mountedName := mountedCapabilityName(name, bundle.Alias)
			if previous, exists := owners[mountedName]; exists {
				return nil, fmt.Errorf("duplicate argument schema %q in bundles %q and %q", mountedName, previous, bundle.ID)
			}
			for _, field := range fields {
				if field.DeclarationKind == "" {
					continue
				}
				if strings.TrimSpace(field.DeclarationKind) != field.DeclarationKind {
					return nil, fmt.Errorf("bundle %q: argument %s.%s has invalid declaration kind %q", bundle.ID, name, field.Name, field.DeclarationKind)
				}
				if field.Kind != ArgString {
					return nil, fmt.Errorf("bundle %q: argument %s.%s declaration references must use ArgString", bundle.ID, name, field.Name)
				}
			}
			owners[mountedName] = bundle.ID
			schemas[mountedName] = append([]ArgFieldSpec(nil), fields...)
		}
	}
	return schemas, nil
}

// BundleDeclarationResolvers merges declaration lookups owned by loaded bundles.
func BundleDeclarationResolvers(bundles ...Bundle) (map[string]DeclarationResolver, error) {
	resolvers := make(map[string]DeclarationResolver)
	owners := make(map[string]string)
	for i := range bundles {
		bundle := &bundles[i]
		for kind, resolver := range bundle.DeclarationResolvers {
			if kind == "" || strings.TrimSpace(kind) != kind {
				return nil, fmt.Errorf("bundle %q: declaration resolver has invalid kind %q", bundle.ID, kind)
			}
			if resolver == nil {
				return nil, fmt.Errorf("bundle %q: declaration resolver for kind %q is nil", bundle.ID, kind)
			}
			if previous, exists := owners[kind]; exists {
				return nil, fmt.Errorf("duplicate declaration resolver for kind %q in bundles %q and %q", kind, previous, bundle.ID)
			}
			owners[kind] = bundle.ID
			resolvers[kind] = resolver
		}
	}
	return resolvers, nil
}

func validateDeclarationResolverCoverage(schemas map[string][]ArgFieldSpec, resolvers map[string]DeclarationResolver) error {
	for actionName, fields := range schemas {
		for _, field := range fields {
			if field.DeclarationKind == "" {
				continue
			}
			if resolvers[field.DeclarationKind] == nil {
				return fmt.Errorf("action %s.%s references declaration kind %q without a registered resolver", actionName, field.Name, field.DeclarationKind)
			}
		}
	}
	return nil
}

type compileConfigValue struct {
	config  map[string]string
	cliArgs []string
}

var eventSpecsContextKey = xctx.NewKey[[]MountedEventSpec]("flow.event.specs")

// EventSpecsFromContext returns the mounted event descriptors installed during
// compilation. Callers must treat the returned slice as read-only.
func EventSpecsFromContext(ctx context.Context) []MountedEventSpec {
	specs, _ := eventSpecsContextKey.From(ctx)
	return specs
}

// EventSpecsFromOptions returns a copy of the mounted event descriptors carried
// by compile options, including those produced by BundleConfigChecked.
func EventSpecsFromOptions(opts []CompileOption) []MountedEventSpec {
	specs := applyCompileOptions(opts).eventSpecs
	return append([]MountedEventSpec(nil), specs...)
}

var compileConfigKey = xctx.NewKey[compileConfigValue]("flow.compile.config")

func WithCompileConfig(ctx context.Context, cfg map[string]string, cliArgs []string) context.Context {
	if len(cfg) == 0 && len(cliArgs) == 0 {
		return ctx
	}
	return compileConfigKey.With(ctx, compileConfigValue{config: cfg, cliArgs: cliArgs})
}

func compileConfigFromCtx(ctx context.Context) (config map[string]string, cliArgs []string) {
	v, _ := compileConfigKey.From(ctx)
	return v.config, v.cliArgs
}

// LineModifiersFromOptions returns the line-indexed modifier lookups
// that the given CompileOptions would install, each filtered through
// mt so non-inheritable metadata modifiers are dropped and unknown
// modifiers pass through for ApplyAll to reject. Sources are preserved.
//
// Used by diagnostics such as nflow explain that need to render inherited
// modifiers without compiling a program. Extensions publish their lookups
// through Bundle.OnPreprocess as CompileOptions.
func LineModifiersFromOptions(mt *ModifierTable, opts []CompileOption) []LineLookup {
	return filterLineMods(mt, applyCompileOptions(opts).lineMods)
}

func filterLineMods(mt *ModifierTable, lookups []LineLookup) []LineLookup {
	if len(lookups) == 0 {
		return nil
	}
	out := make([]LineLookup, len(lookups))
	for i, lk := range lookups {
		out[i] = filterInheritable(lk, mt)
	}
	return out
}
