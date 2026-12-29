package compiler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

type CompileReq struct {
	Source             string
	Name               string
	Line               int
	InheritedPrimaries []PrimaryExtension
	InheritedMeta      map[string]any
	Prepared           *PreparedSource
	// TypeAnalysisInput seeds static analysis for sources compiled by a materializer.
	TypeAnalysisInput TypeDescriptor
	// TypeAnalysisBindings seeds named typed pipeline input bindings for materialized sources.
	TypeAnalysisBindings map[string]TypeDescriptor
	// TypeAnalysisPipelineInputBindings distinguishes typed pipeline inputs from `as` outputs.
	TypeAnalysisPipelineInputBindings map[string]struct{}
	// TypeAnalysisOutput, when set by a materializer, is the expected response
	// contract checked against the analyzed body in strict type mode.
	TypeAnalysisOutput *TypeDescriptor
}

// PreparedSource is the result of preprocessing one source. Its fields are
// intentionally opaque so callers can inspect metadata and pass the value to
// CompileAction without separating the source from its metadata.
type PreparedSource struct {
	source              string
	sourceHash          string
	name                string
	clean               string
	meta                map[string]any
	contributions       PreprocessContributions
	actionIntrospection bool
	indexOnce           sync.Once
	index               SourceIndex
	memo                sync.Map
}

func newPreparedSource(source, name, clean string, meta map[string]any, actionIntrospection bool) *PreparedSource {
	sum := sha256.Sum256([]byte(source))
	return &PreparedSource{
		source:              source,
		sourceHash:          hex.EncodeToString(sum[:]),
		name:                name,
		clean:               clean,
		meta:                meta,
		actionIntrospection: actionIntrospection,
	}
}

// Memoized returns a cached extension-owned value for this prepared source.
// The key must include the extension name and a value-version prefix. Build may
// run more than once concurrently; the stored value is shared read-only.
func (p *PreparedSource) Memoized(key string, build func() any) any {
	if p == nil {
		return build()
	}
	if cached, ok := p.memo.Load(key); ok {
		return cached
	}
	value := build()
	actual, _ := p.memo.LoadOrStore(key, value)
	return actual
}

// Metadata returns a defensive snapshot of the directive metadata associated with this source.
// It copies the top-level map and supported compiler-owned mutable containers,
// including source provenance, source-scope containers, and @symbols maps. Nested
// values are cloned only when supported by the compiler or implementing
// MetaClone. Other values remain shared and must be treated as immutable and
// read-only; this is not a universal deep copy.
func (p *PreparedSource) Metadata() map[string]any {
	if p == nil {
		return nil
	}
	return cloneMetadataSnapshot(p.meta)
}

// MetadataReadOnly returns the prepared metadata without the defensive deep
// copy performed by Metadata. Compiler-owned extension hot paths that only
// read metadata may use this to avoid cloning every included scope. Callers
// MUST treat the returned map and all nested values as immutable.
func (p *PreparedSource) MetadataReadOnly() map[string]any {
	if p == nil {
		return nil
	}
	return p.meta
}

// SourceName returns the original source name without exposing source text.
func (p *PreparedSource) SourceName() string {
	if p == nil {
		return ""
	}
	return p.name
}

// SourceIdentity returns the original source name and its SHA-256 digest.
// It lets callers bind durable state to a prepared source without exposing
// the source text stored inside this opaque value.
func (p *PreparedSource) SourceIdentity() (name, sha256Hex string) {
	if p == nil {
		return "", ""
	}
	if p.sourceHash != "" {
		return p.name, p.sourceHash
	}
	sum := sha256.Sum256([]byte(p.source))
	return p.name, hex.EncodeToString(sum[:])
}

// CleanSource returns the preprocessed source that will be compiled.
func (p *PreparedSource) CleanSource() string {
	if p == nil {
		return ""
	}
	return p.clean
}

// ActionIntrospectionEnabled reports whether this source was prepared with
// Kernel composition capture requested.
func (p *PreparedSource) ActionIntrospectionEnabled() bool {
	return p != nil && p.actionIntrospection
}

// Contributions returns compile-time contributions already computed for this
// source. It does not invoke extension callbacks again.
func (p *PreparedSource) Contributions() PreprocessContributions {
	if p == nil {
		return PreprocessContributions{}
	}
	return PreprocessContributions{
		Primaries:                 append([]PrimaryExtension(nil), p.contributions.Primaries...),
		CompileOpts:               append([]CompileOption(nil), p.contributions.CompileOpts...),
		PrecompiledBareActionSafe: p.contributions.PrecompiledBareActionSafe,
	}
}

type CompileRes struct {
	Program     action.AnyAction
	Meta        map[string]any
	AST         Expr
	ActionGraph *ActionGraph `json:"action_graph,omitempty"`
}

func applyCompileOptions(opts []CompileOption) *compileConfig {
	cfg := &compileConfig{}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		opt(cfg)
	}
	return cfg
}

func PreprocessContributionsFromMeta(meta map[string]any, opts ...CompileOption) PreprocessContributions {
	cfg := applyCompileOptions(opts)
	var out PreprocessContributions
	for _, fn := range cfg.onPreprocess {
		mergePreprocessContributions(&out, fn(meta))
	}
	return out
}

func mergePreprocessContributions(dst *PreprocessContributions, contribution PreprocessContributions) {
	if len(contribution.Primaries) != 0 {
		if len(dst.Primaries) == 0 {
			dst.PrecompiledBareActionSafe = contribution.PrecompiledBareActionSafe
		} else {
			dst.PrecompiledBareActionSafe = dst.PrecompiledBareActionSafe && contribution.PrecompiledBareActionSafe
		}
	}
	dst.Primaries = append(dst.Primaries, contribution.Primaries...)
	dst.CompileOpts = append(dst.CompileOpts, contribution.CompileOpts...)
}

// PrepareSource preprocesses source and computes its extension contributions
// once. Use the returned value when metadata must be inspected before the same
// source is compiled, such as runner materialization.
func PrepareSource(ctx context.Context, dt *DirectiveTable, source, name string, opts ...CompileOption) (*PreparedSource, error) {
	cfg := applyCompileOptions(opts)
	return prepareSource(ctx, dt, source, name, cfg, nil)
}

// PreparedSourceFromPreprocessed binds an existing preprocessing result to its
// original source and computes compile-time contributions without parsing or
// preprocessing the source again.
func PreparedSourceFromPreprocessed(source, name, clean string, meta map[string]any, opts ...CompileOption) *PreparedSource {
	cfg := applyCompileOptions(opts)
	prepared := newPreparedSource(source, name, clean, meta, cfg.actionIntrospection)
	prepareContributions(prepared, cfg)
	return prepared
}

// PreprocessWithOptions preprocesses source with compile-time bundle sources
// and other options applied. It is useful to inspect metadata before compiling.
func PreprocessWithOptions(ctx context.Context, dt *DirectiveTable, source, name string, opts ...CompileOption) (clean string, meta map[string]any, err error) {
	cfg := applyCompileOptions(opts)
	ctx = applyConfigToCtx(ctx, cfg)
	return Preprocess(ctx, dt, source, name)
}

func prepareSource(ctx context.Context, dt *DirectiveTable, source, name string, cfg *compileConfig, inheritedMeta map[string]any) (*PreparedSource, error) {
	ctx = applyConfigToCtx(ctx, cfg)
	meta := make(map[string]any)
	if inheritedMeta != nil {
		for _, inherit := range cfg.scopeInheritors {
			if inherit == nil {
				continue
			}
			if err := inherit(inheritedMeta, meta); err != nil {
				return nil, fmt.Errorf("inherit compile scope: %w", err)
			}
		}
	}
	clean, meta, err := preprocessWithMeta(ctx, dt, source, name, meta)
	if err != nil {
		return nil, err
	}
	prepared := newPreparedSource(source, name, clean, meta, cfg.actionIntrospection)
	prepareContributions(prepared, cfg)
	return prepared, nil
}

func prepareContributions(prepared *PreparedSource, cfg *compileConfig) {
	prepareContributionsVisited(prepared, cfg, make(map[*PreparedSource]struct{}))
}

func prepareContributionsVisited(prepared *PreparedSource, cfg *compileConfig, visited map[*PreparedSource]struct{}) {
	if prepared == nil {
		return
	}
	if _, seen := visited[prepared]; seen {
		return
	}
	visited[prepared] = struct{}{}
	for _, imported := range SourceImports(prepared.meta) {
		if imported.Source != nil {
			imported.Source.actionIntrospection = cfg.actionIntrospection
			prepareContributionsVisited(imported.Source, cfg, visited)
		}
	}
	for _, fn := range cfg.onPreprocess {
		mergePreprocessContributions(&prepared.contributions, fn(prepared.meta))
	}
}

func CompileAction(
	resolver CapabilityResolver,
	dt *DirectiveTable,
	mt *ModifierTable,
	ot *OperatorTable,
	pt *PrimaryExtensionTable,
	opts ...CompileOption,
) *action.BuiltAction[CompileReq, CompileRes] {
	cfg := applyCompileOptions(opts)

	return action.New("compile", func(ctx context.Context, req CompileReq) (CompileRes, error) {
		return runCompile(ctx, cfg, opts, resolver, dt, mt, ot, pt, req)
	}).
		Description("Compile .nflow source into a runnable action").
		Tag("core", "compiler").
		Build()
}

func runCompile(
	ctx context.Context,
	cfg *compileConfig,
	opts []CompileOption,
	resolver CapabilityResolver,
	dt *DirectiveTable,
	mt *ModifierTable,
	ot *OperatorTable,
	pt *PrimaryExtensionTable,
	req CompileReq,
) (CompileRes, error) {
	if req.Prepared == nil && strings.TrimSpace(req.Source) == "" {
		return CompileRes{}, xerr.BadRequest("compile: source is empty")
	}
	if cfg.typeModeErr != nil {
		return CompileRes{}, xerr.Validation(fmt.Sprintf("compile options: %v", cfg.typeModeErr))
	}

	ctx = applyConfigToCtx(ctx, cfg)
	if cfg.typeMode == TypeModeStrict {
		ctx = WithStrictTypesContext(ctx)
	}

	prepared := req.Prepared
	if prepared == nil {
		var err error
		prepared, err = prepareSource(ctx, dt, req.Source, req.Name, cfg, req.InheritedMeta)
		if err != nil {
			return CompileRes{}, err
		}
	}
	// A declaration-only source (@const, @schema, @pipeline, @profile,
	// @include, ...) produces no pipeline tokens after preprocessing.
	// The old check tested for whitespace-only text, which misses the
	// case where the body is entirely `#` comments: comments are not
	// whitespace but the lexer skips them, so the parser sees only EOF.
	// Ask the lexer directly instead of guessing from the string.
	if !hasPipelineBody(prepared.clean) {
		result := CompileRes{Meta: prepared.meta}
		if cfg.actionGraph {
			result.ActionGraph = &ActionGraph{}
		}
		return result, nil
	}

	if isStrictConfig(prepared.meta) {
		ctx = WithStrict(ctx)
	}
	localSymbols := SymbolsFromMeta(prepared.meta)
	if len(localSymbols) > 0 {
		ctx = WithLocalSymbols(ctx, localSymbols)
	}

	effectiveCfg, ctx, ptEffective := applyPreprocessContributions(ctx, cfg, opts, pt, prepared.contributions, req)

	lineMods := filterLineMods(mt, effectiveCfg.lineMods)
	ast, err := NewParserWithFileOffset(ctx, ot, ptEffective, prepared.clean, prepared.name, 0).
		WithLineModifiers(lineMods...).
		Parse()
	if err != nil {
		return CompileRes{}, err
	}
	if validationErr := validateCompileAST(ctx, ast, effectiveCfg, prepared.meta, req.TypeAnalysisBindings); validationErr != nil {
		return CompileRes{}, validationErr
	}
	normalizeImplicitArgumentExpressions(ctx, ast, effectiveCfg.argSchemas, effectiveCfg.atomValueNormalizers)
	if analyzeErr := analyzeWithInitialBindingsContext(
		ctx,
		resolver,
		ast,
		effectiveCfg.typedExpressionChecker,
		effectiveCfg.expressionCompiler,
		req.TypeAnalysisInput,
		effectiveCfg.argSchemas,
		req.TypeAnalysisBindings,
		req.TypeAnalysisPipelineInputBindings,
		req.TypeAnalysisOutput,
		compileSymbolNamespaces(ctx, localSymbols),
	); analyzeErr != nil {
		return CompileRes{}, analyzeErr
	}

	program, err := buildProgram(ctx, resolver, mt, ast, effectiveCfg, prepared.meta, req.TypeAnalysisPipelineInputBindings)
	if err != nil {
		return CompileRes{}, err
	}

	var graph *ActionGraph
	if effectiveCfg.actionGraph {
		graph, err = BuildActionGraph(resolver, ast)
		if err != nil {
			return CompileRes{}, err
		}
	}

	return CompileRes{Program: program, Meta: prepared.meta, AST: ast, ActionGraph: graph}, nil
}

func validateCompileAST(ctx context.Context, ast Expr, cfg *compileConfig, meta map[string]any, initialBindings map[string]TypeDescriptor) error {
	if err := resolveConfigRefsInExpressionsWithOptions(ast, cfg.config, cfg.configCLI, cfg.preserveCLIReferences); err != nil {
		return err
	}
	if err := validateDeclarationReferencesWithContext(ctx, ast, cfg.argSchemas, cfg.declarationResolvers, meta, initialBindings); err != nil {
		return err
	}
	for _, validate := range cfg.validators {
		if validate == nil {
			continue
		}
		if err := validate(ast, meta); err != nil {
			return err
		}
	}
	for _, validate := range cfg.contextValidators {
		if validate == nil {
			continue
		}
		if err := validate(ctx, ast, meta); err != nil {
			return err
		}
	}
	return validateConfigRefs(ast, cfg.config, cfg.cliArgs)
}

// hasPipelineBody reports whether src contains at least one non-EOF
// token. Whitespace, `#` line comments, and `//` line comments are
// skipped by the lexer, so a source that consists only of those is
// correctly identified as body-less.
func hasPipelineBody(src string) bool {
	lex := NewLexer(src)
	return lex.Next().Type != TokEOF
}

func applyConfigToCtx(ctx context.Context, cfg *compileConfig) context.Context {
	if cfg.bundleSources != nil {
		ctx = WithSourceLoader(ctx, cfg.bundleSources.withFallback(sourceLoaderFrom(ctx)))
	}
	ctx = withBundleSymbols(ctx, cfg.bundleSymbols)
	if len(cfg.eventSpecs) > 0 {
		ctx = eventSpecsContextKey.With(ctx, cfg.eventSpecs)
	}
	if cfg.preserveCLIReferences {
		ctx = preserveCLIReferencesKey.With(ctx, true)
	}
	if len(cfg.config) == 0 && len(cfg.cliArgs) == 0 {
		return ctx
	}
	return WithCompileConfig(ctx, cfg.config, cfg.cliArgs)
}

func applyPreprocessContributions(
	ctx context.Context,
	cfg *compileConfig,
	opts []CompileOption,
	pt *PrimaryExtensionTable,
	contributions PreprocessContributions,
	req CompileReq,
) (*compileConfig, context.Context, *PrimaryExtensionTable) {
	effectiveCfg := cfg
	if len(contributions.CompileOpts) > 0 {
		combinedOpts := make([]CompileOption, 0, len(opts)+len(contributions.CompileOpts))
		combinedOpts = append(combinedOpts, opts...)
		combinedOpts = append(combinedOpts, contributions.CompileOpts...)
		effectiveCfg = applyCompileOptions(combinedOpts)
		ctx = applyConfigToCtx(ctx, effectiveCfg)
	}

	ptEffective := pt
	if len(contributions.Primaries) > 0 || len(req.InheritedPrimaries) > 0 {
		var all []PrimaryExtension
		if pt != nil {
			all = append(all, pt.All()...)
		}
		all = append(all, req.InheritedPrimaries...)
		all = append(all, contributions.Primaries...)
		ptEffective = NewPrimaryExtensionTable(all...)
	}

	return effectiveCfg, ctx, ptEffective
}

func buildProgram(
	ctx context.Context,
	resolver CapabilityResolver,
	mt *ModifierTable,
	ast Expr,
	cfg *compileConfig,
	meta map[string]any,
	pipelineInputRoots map[string]struct{},
) (action.AnyAction, error) {
	advisors := cfg.advisors
	if len(cfg.argSchemas) > 0 {
		advisors = append(
			[]AtomAdviseFunc{argSchemaAdvisor(resolver, cfg.argSchemas)},
			advisors...,
		)
	}

	program, err := buildAction(ctx, resolver, mt, ast, cfg.actionIntrospection, cfg.expressionCompiler, pipelineInputRoots, advisors...)
	if err != nil {
		return nil, err
	}

	for _, wrap := range cfg.wrappers {
		if wrap == nil {
			continue
		}
		wrapped, werr := wrap(meta, program)
		if werr != nil {
			return nil, werr
		}
		if wrapped != nil {
			if cfg.actionIntrospection {
				wrapped = action.WithComposition(wrapped, action.IntrospectionComposition{
					Kind: "pipeline_wrapper", Opaque: true,
					Notes: []string{"wrapper internals may be closure-captured and are not expanded"},
					Children: []action.IntrospectionChild{{
						Node: program, Relation: IntrospectionKindWraps, Role: "program",
					}},
				})
			}
			program = wrapped
		}
	}
	return program, nil
}

func Library(
	resolver CapabilityResolver,
	dt *DirectiveTable,
	mt *ModifierTable,
	ot *OperatorTable,
	pt *PrimaryExtensionTable,
	opts ...CompileOption,
) action.Library {
	lib := action.Library{
		Name:        "github.com/nexssp/flow/compiler",
		Description: "Action-based Nexss Flow compiler core",
		Actions: []action.AnyAction{
			CompileAction(resolver, dt, mt, ot, pt, opts...),
			RunAction(),
			CompileAndRun(resolver, dt, mt, ot, pt, opts...),
		},
	}
	if dt != nil {
		lib.Actions = append(lib.Actions, dt.Actions()...)
	}
	if mt != nil {
		lib.Actions = append(lib.Actions, mt.Actions()...)
	}
	if ot != nil {
		lib.Actions = append(lib.Actions, ot.Actions()...)
	}
	return lib
}
