package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/observe"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/compiler/secret"
	flowapproval "github.com/nexssp/flow/extensions/approval"
	flowevents "github.com/nexssp/flow/extensions/events"
)

type Execution struct {
	ExecutionID          string
	Output               any
	SuppressOutput       bool
	Suspension           *ApprovalSuspension
	Meta                 map[string]any
	Resolver             compiler.CapabilityResolver
	CompileDuration      time.Duration
	ProgramBuildDuration time.Duration
	RunDuration          time.Duration

	CompileAllocs          uint64
	CompileAllocBytes      uint64
	ProgramBuildAllocs     uint64
	ProgramBuildAllocBytes uint64
	RunAllocs              uint64
	RunAllocBytes          uint64
}

type Compilation struct {
	Program             action.AnyAction
	AST                 compiler.Expr
	Meta                map[string]any
	Resolver            compiler.CapabilityResolver
	sourceName          string
	sourceHash          string
	precompiledEligible bool
	compileFragment     func(source, name, inputBinding string, inputType compiler.TypeDescriptor) (compiler.Expr, error)
}

type executionProgram struct {
	action     action.AnyAction
	meta       map[string]any
	resolver   compiler.CapabilityResolver
	sourceName string
	sourceHash string
}

// SourceIdentity returns the source name and SHA-256 digest used to create the
// compilation, without exposing retained source text.
func (c Compilation) SourceIdentity() (name, sha256Hex string) {
	return c.sourceName, c.sourceHash
}

// PrecompiledKernelEligible reports whether the source passed the runner's
// fail-closed option and preprocessing checks for the static bare-action slice.
func (c Compilation) PrecompiledKernelEligible() bool { return c.precompiledEligible }

// CompileFragment compiles a Flow fragment, such as a @pipeline body, with
// this compilation's compiler options, metadata, and bundled primaries. The
// named input keeps the dynamic RuntimeInput behavior used by callers that do
// not have a declared schema descriptor.
func (c Compilation) CompileFragment(source, name, inputBinding string) (compiler.Expr, error) {
	return c.CompileFragmentWithInputType(source, name, inputBinding, compiler.TypeDescriptor{})
}

// CompileFragmentWithInputType compiles a Flow fragment with a declared input
// type descriptor. The descriptor seeds both the initial TypeAnalysisInput and
// the named input binding, mirroring source pipeline materialization.
func (c Compilation) CompileFragmentWithInputType(source, name, inputBinding string, inputType compiler.TypeDescriptor) (compiler.Expr, error) {
	if c.compileFragment == nil {
		return nil, errors.New("runner: compilation does not support compiling Flow fragments")
	}
	return c.compileFragment(source, name, inputBinding, inputType)
}

func topLevelDurableStep(journal action.Journal, meta map[string]any, sourceName, entryName string) (string, bool) {
	if journal == nil || len(flowapproval.DeclarationsFromMeta(meta)) != 0 {
		return "", false
	}
	return fmt.Sprintf("flow|%s|%s", sourceName, entryName), true
}

type EntryPoint struct {
	Name    string
	Payload any
}

// ProviderCleanupPanicError preserves the original panic value while exposing
// cleanup failures encountered during panic unwinding. Recover callers can use
// errors.Is/As on the panic value to inspect CleanupError.
type ProviderCleanupPanicError struct {
	PanicValue   any
	CleanupError error
}

func (p ProviderCleanupPanicError) Error() string {
	return fmt.Sprintf("Flow invocation panicked (%v); provider cleanup failed: %v", p.PanicValue, p.CleanupError)
}

func (p ProviderCleanupPanicError) Unwrap() error { return p.CleanupError }

func readMemStats(dst *runtime.MemStats) {
	runtime.ReadMemStats(dst)
}

var defaultRunAction = compiler.RunAction()

type executionContextSetup func(context.Context, GeneratedConfig, compiler.CapabilityResolver, map[string]any) context.Context

type executionErrorHandler func(context.Context, error, string) func(error) error

func withExecutionContext(ctx context.Context, cfg Config, resolver compiler.CapabilityResolver, meta map[string]any) context.Context {
	return withExecutionContextUsingCompiler(ctx, cfg, resolver, meta, func(ctx context.Context, cfg Config, meta map[string]any) context.Context {
		return contracts.WithCompiler(ctx, compilerAdapter{cfg: cfg, inheritedMeta: meta, compileContext: ctx})
	})
}

func withExecutionContextUsingCompiler(
	ctx context.Context,
	cfg Config,
	resolver compiler.CapabilityResolver,
	meta map[string]any,
	installCompiler func(context.Context, Config, map[string]any) context.Context,
) context.Context {
	cfg.Resolver = resolver
	ctx = compiler.WithExpressionMemoryBudget(ctx, cfg.ExpressionMemoryBudget)
	ctx = flowevents.InstallPublisher(ctx, meta)
	if cfg.secretScrubber != nil {
		ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	}
	if installCompiler != nil {
		ctx = installCompiler(ctx, cfg, meta)
	}
	ctx = contracts.WithActionResolver(ctx, resolver)
	return contracts.WithFileResolver(ctx, cfg.FileResolver)
}

func runtimeConfigFrom(cfg Config) GeneratedConfig {
	return GeneratedConfig{
		Resolver:               cfg.Resolver,
		FileResolver:           cfg.FileResolver,
		ExpressionMemoryBudget: cfg.ExpressionMemoryBudget,
		Journal:                cfg.Journal,
		IdempotencyStore:       cfg.IdempotencyStore,
		Hooks:                  cfg.Hooks,
		secretScrubber:         cfg.secretScrubber,
		EventSink:              cfg.EventSink,
		MeasureAllocs:          cfg.MeasureAllocs,
		ArgSchemas:             cfg.ArgSchemas,
		EventSpecs:             cfg.EventSpecs,
		serviceProviders:       cfg.serviceProviders,
	}
}

func Compile(ctx context.Context, cfg Config, src, name string) (Compilation, error) {
	return CompileWithOptions(ctx, cfg, src, name)
}

func CompileWithOptions(ctx context.Context, cfg Config, src, name string, opts ...compiler.CompileOption) (Compilation, error) {
	ctx = contextWithDiagnosticScrubber(ctx, cfg)
	if len(opts) > 0 {
		cfg.CompileOpts = append(append([]compiler.CompileOption(nil), cfg.CompileOpts...), opts...)
	}
	prepared, err := compiler.PrepareSource(ctx, cfg.Directives, src, name, cfg.CompileOpts...)
	if err != nil {
		return Compilation{}, newCompileDiagnosticError(ctx, err)
	}
	compiled, err := compilePrepared(ctx, cfg, prepared)
	if err != nil {
		return compiled, newCompileDiagnosticError(ctx, err)
	}
	return compiled, nil
}

var errPreparedSourceRequired = errors.New("runner: prepared source is required")

// CompilePrepared compiles a source that has already completed preprocessing.
// It is useful when a caller must inspect the same directive metadata before
// compiling and should not repeat the preprocessing pass.
func CompilePrepared(ctx context.Context, cfg Config, prepared *compiler.PreparedSource) (Compilation, error) {
	if prepared == nil {
		return Compilation{}, newCompileDiagnosticError(ctx, errPreparedSourceRequired)
	}
	ctx = contextWithDiagnosticScrubber(ctx, cfg)
	compiled, err := compilePrepared(ctx, cfg, prepared)
	if err != nil {
		return compiled, newCompileDiagnosticError(ctx, err)
	}
	return compiled, nil
}

// CompilePreparedForPrecompiledBuild compiles a prepared source only when its
// bundle and preprocessing contributions are compatible with the generated
// bare-action Kernel program. The resulting Compilation remains a build-time
// value and must not be used as a per-execution generated program.
func CompilePreparedForPrecompiledBuild(ctx context.Context, cfg Config, prepared *compiler.PreparedSource) (Compilation, error) {
	if prepared == nil {
		return Compilation{}, newCompileDiagnosticError(ctx, errPreparedSourceRequired)
	}
	ctx = contextWithDiagnosticScrubber(ctx, cfg)
	if err := compiler.ValidateGeneratedBareActionOptions(cfg.CompileOpts, prepared.Contributions()); err != nil {
		return Compilation{}, newCompileDiagnosticError(ctx, err)
	}
	ctx = compiler.WithPreservedCLIReferencesContext(ctx)
	cfg.CompileOpts = append(append([]compiler.CompileOption(nil), cfg.CompileOpts...), compiler.WithPreservedCLIReferences())
	compiled, err := compilePrepared(ctx, cfg, prepared)
	if err != nil {
		return compiled, newCompileDiagnosticError(ctx, err)
	}
	compiled.precompiledEligible = true
	return compiled, nil
}

func Preflight(ctx context.Context, cfg Config, src, name string) (*compiler.PreparedSource, error) {
	return compiler.PrepareSource(ctx, cfg.Directives, src, name, cfg.CompileOpts...)
}

func ExecutePrepared(
	ctx context.Context,
	cfg Config,
	prepared *compiler.PreparedSource,
	entry EntryPoint,
	extraOpts ...compiler.CompileOption,
) (Execution, error) {
	if prepared == nil {
		return Execution{}, newCompileDiagnosticError(ctx, errPreparedSourceRequired)
	}
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()
	ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	ctx, executionID, identityErr := ensureExecutionIdentity(ctx, cfg)
	if identityErr != nil {
		return Execution{}, newSanitizedDiagnosticError(ctx, identityErr, "setup")
	}
	if len(extraOpts) > 0 {
		cfg.CompileOpts = append(append([]compiler.CompileOption{}, cfg.CompileOpts...), extraOpts...)
	}

	compileStart := time.Now()
	var startStats, compileStats, runStats runtime.MemStats
	if cfg.MeasureAllocs {
		readMemStats(&startStats)
	}

	compiled, err := compilePrepared(ctx, cfg, prepared)
	compileDuration := time.Since(compileStart)
	if cfg.MeasureAllocs {
		readMemStats(&compileStats)
	}
	if err != nil {
		result := Execution{ExecutionID: executionID, Meta: compiled.Meta, Resolver: compiled.Resolver, CompileDuration: compileDuration}
		fillCompileAllocs(&result, cfg.MeasureAllocs, &startStats, &compileStats)
		return result, newSanitizedDiagnosticError(ctx, err, "compile")
	}
	if entry.Name == "" {
		result := Execution{ExecutionID: executionID, Meta: compiled.Meta, Resolver: compiled.Resolver, CompileDuration: compileDuration}
		fillCompileAllocs(&result, cfg.MeasureAllocs, &startStats, &compileStats)
		return result, newSanitizedDiagnosticError(ctx, errors.New("runner: entrypoint name is required"), "entrypoint")
	}

	entryAction, ok := compiled.Resolver.Action(entry.Name)
	if !ok {
		result := Execution{ExecutionID: executionID, Meta: compiled.Meta, Resolver: compiled.Resolver, CompileDuration: compileDuration}
		fillCompileAllocs(&result, cfg.MeasureAllocs, &startStats, &compileStats)
		return result, newSanitizedDiagnosticError(ctx, fmt.Errorf("runner: entrypoint %q is not registered in the compiled source", entry.Name), "entrypoint")
	}

	ctx = compiler.WithBundleSymbolsFromOptions(ctx, cfg.CompileOpts)
	if syms := compiler.SymbolsFromMeta(compiled.Meta); len(syms) > 0 {
		ctx = compiler.WithLocalSymbols(ctx, syms)
	}

	ctx = withExecutionContext(ctx, cfg, compiled.Resolver, compiled.Meta)
	ctx = compiler.WithExpressionScope(ctx, entry.Payload)

	runStart := time.Now()
	preparedName := prepared.SourceName()
	runProgram := func(runCtx context.Context, input any) (any, error) {
		return action.InvokeAny(runCtx, entryAction, input)
	}
	if stepName, ok := topLevelDurableStep(cfg.Journal, compiled.Meta, preparedName, entry.Name); ok {
		runProgram = action.Durable[any, any](cfg.Journal, stepName)(runProgram)
	}
	output, suspension, runErr := runApprovalAware(
		ctx,
		cfg.Journal,
		executionID,
		prepared.SourceText(),
		preparedName,
		entry.Name,
		entry.Payload,
		prepared.MetadataReadOnly(),
		func() (any, error) {
			return invokeWithServiceProviders(ctx, cfg.serviceProviders, func(runCtx context.Context) (any, error) {
				return runProgram(runCtx, entry.Payload)
			})
		},
	)
	var runDiagnostic *DiagnosticError
	if runErr != nil {
		runDiagnostic = newSanitizedDiagnosticError(ctx, runErr, "run")
	}
	output, suppressOutput := unwrapOutput(output)
	output = cfg.secretScrubber.Sanitize(output)
	runErr = cfg.secretScrubber.SanitizeError(runErr)
	runDuration := time.Since(runStart)
	if cfg.MeasureAllocs {
		readMemStats(&runStats)
	}

	result := Execution{
		ExecutionID:     executionID,
		Output:          output,
		SuppressOutput:  suppressOutput,
		Suspension:      suspension,
		Meta:            compiled.Meta,
		Resolver:        compiled.Resolver,
		CompileDuration: compileDuration,
		RunDuration:     runDuration,
	}
	fillCompileAllocs(&result, cfg.MeasureAllocs, &startStats, &compileStats)
	fillRunAllocs(&result, cfg.MeasureAllocs, &compileStats, &runStats)
	if runErr != nil {
		if runDiagnostic != nil && runDiagnostic.hasSanitized {
			return result, newSanitizedDiagnosticErrorWithSnapshot(runErr, "run", runDiagnostic)
		}
		return result, newSanitizedDiagnosticError(ctx, runErr, "run")
	}
	return result, nil
}

func compilePrepared(ctx context.Context, cfg Config, prepared *compiler.PreparedSource) (Compilation, error) {
	cfg.CompileOpts = compileOptsWithRunnerPolicies(cfg)
	strictTypes, strictErr := compiler.StrictTypesFromOptions(cfg.CompileOpts...)
	if strictErr != nil {
		return Compilation{}, strictErr
	}
	if strictTypes {
		ctx = compiler.WithStrictTypesContext(ctx)
	}
	// Execution-start recording is lightweight; secret capture hooks are added
	// only to actions with declared Secret-bearing contracts.
	if cfg.EventSink != nil {
		cfg.Hooks = append(append([]action.AnyHook(nil), cfg.Hooks...), observe.Hook(cfg.EventSink))
	}
	return compileSource(ctx, cfg, prepared, true)
}

func compileSource(ctx context.Context, cfg Config, prepared *compiler.PreparedSource, runtimeEntryInput bool) (Compilation, error) {
	return compileSourceWithCache(ctx, cfg, prepared, runtimeEntryInput, make(map[string]Compilation))
}

func compileImportedSource(ctx context.Context, cfg Config, imported compiler.SourceImport, importedCache map[string]Compilation) (Compilation, error) {
	ctx = compiler.WithSourceNamespace(ctx, imported.Namespace)
	namespace := compiler.SourceNamespaceFromContext(ctx)
	cacheKey := ""
	if name, hash := imported.Source.SourceIdentity(); name != "" && hash != "" {
		cacheKey = namespace + "\x00" + name + "\x00" + hash
	}
	if cacheKey != "" {
		if child, cached := importedCache[cacheKey]; cached {
			return child, nil
		}
	}
	child, err := compileSourceWithCache(ctx, cfg, imported.Source, false, importedCache)
	if err != nil {
		return Compilation{}, compiler.SourceError(imported.Position, "@include %s: %w", imported.Namespace, err)
	}
	if cacheKey != "" {
		importedCache[cacheKey] = child
	}
	return child, nil
}

func compileSourceWithCache(ctx context.Context, cfg Config, prepared *compiler.PreparedSource, runtimeEntryInput bool, importedCache map[string]Compilation) (Compilation, error) {
	meta := maps.Clone(prepared.MetadataReadOnly())
	ctx = compiler.WithLocalSymbols(ctx, compiler.SymbolsFromMeta(meta))
	resolver, err := newExecutionResolverWithScrubber(cfg.Resolver, cfg.Hooks, cfg.secretScrubber)
	if err != nil {
		return Compilation{}, err
	}

	for _, imported := range compiler.SourceImports(meta) {
		child, childErr := compileImportedSource(ctx, cfg, imported, importedCache)
		if childErr != nil {
			return Compilation{}, childErr
		}
		if exportErr := mountSourceModule(cfg, resolver, imported, child); exportErr != nil {
			return Compilation{}, exportErr
		}
	}

	if syms := compiler.SymbolsFromMeta(meta); len(syms) > 0 {
		ctx = compiler.WithLocalSymbols(ctx, syms)
	}
	topContribs := prepared.Contributions()

	compileSubValuesWithInputBindingsAndOutput := func(subName, subSource string, modifiers []compiler.ModifierValue, analysisInput compiler.TypeDescriptor, analysisBindings map[string]compiler.TypeDescriptor, analysisOutput *compiler.TypeDescriptor) (action.AnyAction, error) {
		var pipelineInputBindings map[string]struct{}
		if len(analysisBindings) > 0 {
			pipelineInputBindings = make(map[string]struct{}, len(analysisBindings))
			for name := range analysisBindings {
				pipelineInputBindings[name] = struct{}{}
			}
		}
		wrapperMods, bodyMods := SplitPipelineModifierValues(cfg.Modifiers, modifiers)

		subOpts := append([]compiler.CompileOption(nil), cfg.CompileOpts...)
		subOpts = append(subOpts, topContribs.CompileOpts...)
		if len(bodyMods) > 0 {
			capturedValues := append([]compiler.ModifierValue(nil), bodyMods...)
			capturedRaw := make([]string, len(capturedValues))
			for i, value := range capturedValues {
				capturedRaw[i] = value.Raw
			}
			subOpts = append(subOpts, compiler.WithLineModifiers(compiler.LineLookup{
				Source: compiler.ModifierSource{Kind: "pipeline", Label: subName},
				Fn:     func(int) []string { return capturedRaw },
				ValueFn: func(int) []compiler.ModifierValue {
					return append([]compiler.ModifierValue(nil), capturedValues...)
				},
			}))
		}

		subRes, subErr := compiler.CompileAction(
			resolver, cfg.Directives, cfg.Modifiers,
			cfg.Operators, cfg.Primaries, subOpts...,
		).Do(ctx, compiler.CompileReq{
			Source:                            subSource,
			Name:                              subName,
			InheritedPrimaries:                topContribs.Primaries,
			InheritedMeta:                     meta,
			TypeAnalysisInput:                 analysisInput,
			TypeAnalysisBindings:              analysisBindings,
			TypeAnalysisPipelineInputBindings: pipelineInputBindings,
			TypeAnalysisOutput:                analysisOutput,
		})
		if subErr != nil {
			return nil, subErr
		}

		program := subRes.Program
		if len(wrapperMods) > 0 && cfg.Modifiers != nil {
			applied, merr := cfg.Modifiers.ApplyAllValues(program, wrapperMods)
			if merr != nil {
				return nil, merr
			}
			if _, introspected := program.(action.IntrospectionProvider); introspected {
				applied = action.WithComposition(applied, action.IntrospectionComposition{
					Kind: "pipeline_modifier", Opaque: true,
					Notes: []string{"modifier values are omitted"},
					Children: []action.IntrospectionChild{{
						Node: program, Relation: compiler.IntrospectionKindWraps, Role: "program",
					}},
				})
			}
			program = applied
		}
		return program, nil
	}
	compileSubValuesWithInputAndBindings := func(subName, subSource string, modifiers []compiler.ModifierValue, analysisInput compiler.TypeDescriptor, analysisBindings map[string]compiler.TypeDescriptor) (action.AnyAction, error) {
		return compileSubValuesWithInputBindingsAndOutput(subName, subSource, modifiers, analysisInput, analysisBindings, nil)
	}
	compileSubValuesWithInput := func(subName, subSource string, modifiers []compiler.ModifierValue, analysisInput compiler.TypeDescriptor) (action.AnyAction, error) {
		return compileSubValuesWithInputAndBindings(subName, subSource, modifiers, analysisInput, nil)
	}
	compileSubValues := func(subName, subSource string, modifiers []compiler.ModifierValue) (action.AnyAction, error) {
		return compileSubValuesWithInput(subName, subSource, modifiers, compiler.TypeDescriptor{})
	}
	compileSub := func(subName, subSource string, mods ...string) (action.AnyAction, error) {
		values := make([]compiler.ModifierValue, len(mods))
		for i, raw := range mods {
			values[i] = compiler.ModifierValue{Raw: raw}
		}
		return compileSubValues(subName, subSource, values)
	}

	eventSpecs := eventSpecsForConfig(cfg)

	for _, m := range cfg.Materializers {
		if m == nil {
			continue
		}
		if matErr := m(compiler.MaterializeReq{
			Ctx:                         ctx,
			Meta:                        meta,
			Resolver:                    resolver,
			Compile:                     compileSub,
			CompileValues:               compileSubValues,
			CompileWithAnalysisInput:    compileSubValuesWithInput,
			CompileWithAnalysisBindings: compileSubValuesWithInputAndBindings,
			CompileWithAnalysisOutput:   compileSubValuesWithInputBindingsAndOutput,
			EventSpecs:                  eventSpecs,
			Introspection:               prepared.ActionIntrospectionEnabled(),
		}); matErr != nil {
			return Compilation{Meta: meta, Resolver: resolver}, fmt.Errorf("materialize: %w", matErr)
		}
	}

	ctx = withExecutionContext(ctx, cfg, resolver, meta)

	compileAct := compiler.CompileAction(
		resolver, cfg.Directives, cfg.Modifiers,
		cfg.Operators, cfg.Primaries, cfg.CompileOpts...,
	)
	compiledRes, err := compileAct.Do(ctx, compiler.CompileReq{
		Prepared:          prepared,
		TypeAnalysisInput: compiler.TypeDescriptor{RuntimeInput: runtimeEntryInput},
	})
	if err != nil {
		return Compilation{Meta: meta, Resolver: resolver}, err
	}
	sourceName, sourceHash := prepared.SourceIdentity()
	compiled := Compilation{
		Program:    compiledRes.Program,
		AST:        compiledRes.AST,
		Meta:       meta,
		Resolver:   resolver,
		sourceName: sourceName,
		sourceHash: sourceHash,
	}
	compiled.compileFragment = newCompilationFragmentCompiler(ctx, cfg, resolver, meta, topContribs)
	return compiled, nil
}

func newCompilationFragmentCompiler(ctx context.Context, cfg Config, resolver compiler.CapabilityResolver, meta map[string]any, topContribs compiler.PreprocessContributions) func(source, name, inputBinding string, inputType compiler.TypeDescriptor) (compiler.Expr, error) {
	return func(fragmentSource, fragmentName, inputBinding string, inputType compiler.TypeDescriptor) (compiler.Expr, error) {
		fragmentOpts := append([]compiler.CompileOption(nil), cfg.CompileOpts...)
		fragmentOpts = append(fragmentOpts, topContribs.CompileOpts...)
		var bindings map[string]compiler.TypeDescriptor
		var pipelineInputBindings map[string]struct{}
		if inputBinding != "" {
			if inputType.Type == nil && inputType.Object == nil {
				inputType = compiler.TypeDescriptor{RuntimeInput: true}
			}
			bindings = map[string]compiler.TypeDescriptor{inputBinding: inputType}
			pipelineInputBindings = map[string]struct{}{inputBinding: {}}
		}
		res, err := compiler.CompileAction(
			resolver, cfg.Directives, cfg.Modifiers,
			cfg.Operators, cfg.Primaries, fragmentOpts...,
		).Do(ctx, compiler.CompileReq{
			Source:                            fragmentSource,
			Name:                              fragmentName,
			InheritedPrimaries:                topContribs.Primaries,
			InheritedMeta:                     meta,
			TypeAnalysisInput:                 inputType,
			TypeAnalysisBindings:              bindings,
			TypeAnalysisPipelineInputBindings: pipelineInputBindings,
		})
		if err != nil {
			return nil, err
		}
		return res.AST, nil
	}
}

func eventSpecsForConfig(cfg Config) []compiler.MountedEventSpec {
	if len(cfg.EventSpecs) > 0 {
		return cfg.EventSpecs
	}
	return compiler.EventSpecsFromOptions(cfg.CompileOpts)
}

func Execute(ctx context.Context, cfg Config, src, name string, payload map[string]any) (Execution, error) {
	return executeWithCompileMetadataHook(ctx, cfg, src, name, payload, nil)
}

// ExecutePreparedSource executes a complete Flow source that has already
// completed preprocessing, avoiding a second preprocessing pass.
func ExecutePreparedSource(ctx context.Context, cfg Config, prepared *compiler.PreparedSource, payload map[string]any) (Execution, error) {
	if prepared == nil {
		return Execution{}, newCompileDiagnosticError(ctx, errPreparedSourceRequired)
	}
	return executeSource(ctx, cfg, prepared.SourceText(), prepared.SourceName(), payload, prepared, nil)
}

// executeWithCompileMetadataHook lets the run wrapper add per-run hooks after
// preprocessing exposes directive metadata, without preprocessing the source twice.
func executeWithCompileMetadataHook(
	ctx context.Context,
	cfg Config,
	src, name string,
	payload map[string]any,
	beforeCompile func(*Config, map[string]any),
) (Execution, error) {
	return executeSource(ctx, cfg, src, name, payload, nil, beforeCompile)
}

func executeSource(
	ctx context.Context,
	cfg Config,
	src, name string,
	payload map[string]any,
	prepared *compiler.PreparedSource,
	beforeCompile func(*Config, map[string]any),
) (Execution, error) {
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()
	ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	ctx, executionID, identityErr := ensureExecutionIdentity(ctx, cfg)
	if identityErr != nil {
		return Execution{}, newSanitizedDiagnosticError(ctx, identityErr, "setup")
	}
	compileStart := time.Now()

	var startStats, compileStats runtime.MemStats
	if cfg.MeasureAllocs {
		readMemStats(&startStats)
	}

	var compiled Compilation
	var err error
	if prepared == nil {
		prepared, err = Preflight(ctx, cfg, src, name)
	}
	if err == nil {
		if beforeCompile != nil {
			beforeCompile(&cfg, prepared.Metadata())
		}
		compiled, err = compilePrepared(ctx, cfg, prepared)
	}
	compileDuration := time.Since(compileStart)
	if cfg.MeasureAllocs {
		readMemStats(&compileStats)
	}
	if err != nil {
		result := Execution{ExecutionID: executionID, Meta: compiled.Meta, Resolver: compiled.Resolver, CompileDuration: compileDuration}
		fillCompileAllocs(&result, cfg.MeasureAllocs, &startStats, &compileStats)
		return result, newSanitizedDiagnosticError(ctx, err, "compile")
	}
	result, err := executeCompiled(ctx, cfg, compiled, src, name, payload, executionID, compileDuration, &startStats, &compileStats, &compileStats)
	if err != nil {
		return result, newSanitizedDiagnosticError(ctx, err, "run")
	}
	return result, nil
}

// ExecuteCompiled executes a previously compiled program without compiling it again.
// cfg, src, and name must match the values used to create compiled; src and name
// are used for approval identity. The compilation's program, resolver, and other
// retained state are reused intentionally, so this is warm repeated execution,
// not a process-cold-start benchmark. Each call gets its own execution identity.
func ExecuteCompiled(ctx context.Context, cfg Config, compiled Compilation, src, name string, payload map[string]any) (Execution, error) {
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()
	ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	ctx, executionID, identityErr := ensureExecutionIdentity(ctx, cfg)
	if identityErr != nil {
		return Execution{}, newSanitizedDiagnosticError(ctx, identityErr, "setup")
	}
	var runStartStats runtime.MemStats
	if cfg.MeasureAllocs {
		readMemStats(&runStartStats)
	}
	result, err := executeCompiled(ctx, cfg, compiled, src, name, payload, executionID, 0, nil, nil, &runStartStats)
	if err != nil {
		return result, newSanitizedDiagnosticError(ctx, err, "run")
	}
	return result, nil
}

func executeCompiled(
	ctx context.Context,
	cfg Config,
	compiled Compilation,
	src, name string,
	payload map[string]any,
	executionID string,
	compileDuration time.Duration,
	compileStartStats, compileEndStats, runStartStats *runtime.MemStats,
) (Execution, error) {
	runtimeCfg := runtimeConfigFrom(cfg)
	program := executionProgram{
		action:     compiled.Program,
		meta:       compiled.Meta,
		resolver:   compiled.Resolver,
		sourceName: compiled.sourceName,
		sourceHash: compiled.sourceHash,
	}
	setupExecutionContext := func(ctx context.Context, _ GeneratedConfig, resolver compiler.CapabilityResolver, meta map[string]any) context.Context {
		ctx = compiler.WithBundleSymbolsFromOptions(ctx, cfg.CompileOpts)
		return withExecutionContext(ctx, cfg, resolver, meta)
	}
	return executeProgramWithSourceHash(
		ctx, runtimeCfg, program, src, sourceDigest(src), name, payload, executionID,
		compileDuration, compileStartStats, compileEndStats, runStartStats, setupExecutionContext, sourceExecutionErrorHandler,
	)
}

func executeProgramWithSourceHash(
	ctx context.Context,
	cfg GeneratedConfig,
	program executionProgram,
	_, sourceHash, name string,
	payload map[string]any,
	executionID string,
	compileDuration time.Duration,
	compileStartStats, compileEndStats, runStartStats *runtime.MemStats,
	setupExecutionContext executionContextSetup,
	handleExecutionError executionErrorHandler,
) (Execution, error) {
	if program.action == nil {
		result := Execution{ExecutionID: executionID, Meta: program.meta, Resolver: program.resolver, CompileDuration: compileDuration}
		if compileStartStats != nil && compileEndStats != nil {
			fillCompileAllocs(&result, cfg.MeasureAllocs, compileStartStats, compileEndStats)
		}
		return result, xerr.BadRequest("compile: no runnable Flow expression remained after preprocessing. Here, source means the .nflow program text, not a JSON payload field or symbol. A declaration such as @pipeline NAME defines a reusable action but does not execute it; add a top-level call such as `{} -> pipeline.NAME`. If the file already has a top-level call, inspect what Flow parsed with `nflow info <file>` and confirm the command is running the saved file you inspected.")
	}
	if program.sourceName == "" || program.sourceHash == "" || program.sourceName != name || program.sourceHash != sourceHash {
		return Execution{ExecutionID: executionID, Meta: program.meta, Resolver: program.resolver, CompileDuration: compileDuration},
			xerr.Conflict("compiled source identity does not match the supplied source; recompile before execution")
	}
	var runStats runtime.MemStats

	if syms := compiler.SymbolsFromMeta(program.meta); len(syms) > 0 {
		ctx = compiler.WithLocalSymbols(ctx, syms)
	}

	ctx = setupExecutionContext(ctx, cfg, program.resolver, program.meta)
	ctx = compiler.WithExpressionScope(ctx, payload)
	runProgram := func(runCtx context.Context, input any) (any, error) {
		runRes, runErr := defaultRunAction.Do(runCtx, compiler.RunReq{
			Program: program.action,
			Payload: input,
		})
		return runRes.Output, runErr
	}
	if stepName, ok := topLevelDurableStep(cfg.Journal, program.meta, name, "main"); ok {
		runProgram = action.Durable[any, any](cfg.Journal, stepName)(runProgram)
	}
	runStart := time.Now()
	output, suspension, err := runApprovalAwareWithSourceHash(
		ctx,
		cfg.Journal,
		executionID,
		sourceHash,
		name,
		"",
		payload,
		program.meta,
		func() (any, error) {
			return invokeWithServiceProviders(ctx, cfg.serviceProviders, func(runCtx context.Context) (any, error) {
				return runProgram(runCtx, payload)
			})
		},
	)
	output, suppressOutput := unwrapOutput(output)
	output = cfg.secretScrubber.Sanitize(output)
	var finalizeRunError func(error) error
	if err != nil && handleExecutionError != nil {
		finalizeRunError = handleExecutionError(ctx, err, "run")
	}
	err = cfg.secretScrubber.SanitizeError(err)
	runDuration := time.Since(runStart)

	if cfg.MeasureAllocs {
		readMemStats(&runStats)
	}

	result := Execution{
		ExecutionID:     executionID,
		Output:          output,
		SuppressOutput:  suppressOutput,
		Suspension:      suspension,
		Meta:            program.meta,
		Resolver:        program.resolver,
		CompileDuration: compileDuration,
		RunDuration:     runDuration,
	}
	if cfg.MeasureAllocs {
		if compileStartStats != nil && compileEndStats != nil {
			fillCompileAllocs(&result, true, compileStartStats, compileEndStats)
		}
		fillRunAllocs(&result, true, runStartStats, &runStats)
	}
	if err != nil {
		if finalizeRunError != nil {
			return result, finalizeRunError(err)
		}
		return result, err
	}
	return result, nil
}

func invokeWithRunScope(ctx context.Context, invoke func(context.Context) (any, error)) (output any, err error) {
	return invokeWithServiceProviders(ctx, nil, invoke)
}

func invokeWithServiceProviders(ctx context.Context, providers []contracts.ServiceProvider, invoke func(context.Context) (any, error)) (output any, err error) {
	runCtx, scope := compiler.NewRunScope(ctx)
	defer func() {
		if recovered := recover(); recovered != nil {
			if cleanupErr := scope.Close(runCtx); cleanupErr != nil {
				panic(ProviderCleanupPanicError{PanicValue: recovered, CleanupError: cleanupErr})
			}
			panic(recovered)
		}
		err = errors.Join(err, ctx.Err(), scope.Close(runCtx))
	}()
	registry := contracts.NewServiceRegistry()
	runCtx = contracts.WithServiceRegistry(runCtx, registry)
	lookup, ok := contracts.ServiceRegistryFromContext(runCtx)
	if !ok {
		return nil, errors.New("runner: invocation service registry is unavailable")
	}
	for _, provider := range providers {
		if ctxErr := runCtx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("service provider %q initialization canceled: %w", provider.ID, ctxErr)
		}
		values, cleanup, providerErr := provider.New(runCtx, lookup)
		if cleanup != nil {
			if _, registerErr := scope.Register(compiler.RunCleanupFunc(cleanup)); registerErr != nil {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), 10*time.Second)
				cleanupErr := invokeImmediateServiceCleanup(cleanupCtx, cleanup)
				cancel()
				return nil, errors.Join(
					fmt.Errorf("service provider %q cleanup registration failed: %w", provider.ID, registerErr),
					cleanupErr,
				)
			}
		}
		if providerErr != nil {
			return nil, fmt.Errorf("service provider %q: %w", provider.ID, providerErr)
		}
		if ctxErr := runCtx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("service provider %q initialization canceled: %w", provider.ID, ctxErr)
		}
		declared := make(map[string]struct{}, len(provider.Provides))
		for _, slot := range provider.Provides {
			declared[slot] = struct{}{}
		}
		outputSlots := make([]string, 0, len(values))
		for slot := range values {
			outputSlots = append(outputSlots, slot)
		}
		slices.Sort(outputSlots)
		for _, slot := range outputSlots {
			if _, ok := declared[slot]; !ok {
				return nil, fmt.Errorf("service provider %q returned undeclared service slot %q", provider.ID, slot)
			}
		}
		providedSlots := slices.Clone(provider.Provides)
		slices.Sort(providedSlots)
		for _, slot := range providedSlots {
			value, ok := values[slot]
			if !ok {
				return nil, fmt.Errorf("service provider %q did not return declared service slot %q", provider.ID, slot)
			}
			if validationErr := validateServiceProviderValue(provider, slot, value); validationErr != nil {
				return nil, validationErr
			}
			if registerErr := registry.Register(slot, value); registerErr != nil {
				return nil, fmt.Errorf("service provider %q: %w", provider.ID, registerErr)
			}
		}
	}
	if ctxErr := runCtx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	output, err = invoke(runCtx)
	return output, err
}

func validateServiceProviderValue(provider contracts.ServiceProvider, slot string, value any) error {
	want, typed := provider.SlotTypes[slot]
	if !typed {
		return nil
	}
	got := reflect.TypeOf(value)
	if got != nil && got.AssignableTo(want) {
		return nil
	}
	return xerr.Internal(fmt.Sprintf("service provider %q returned %T for slot %q, which does not satisfy its declared type %s", provider.ID, value, slot, want))
}

func invokeImmediateServiceCleanup(ctx context.Context, cleanup contracts.ServiceCleanupFunc) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("cleanup callback panicked: %v", recovered)
		}
	}()
	return cleanup(ctx)
}

func fillCompileAllocs(dst *Execution, enabled bool, before, after *runtime.MemStats) {
	if !enabled {
		return
	}
	dst.CompileAllocs = after.Mallocs - before.Mallocs
	dst.CompileAllocBytes = after.TotalAlloc - before.TotalAlloc
}

func fillRunAllocs(dst *Execution, enabled bool, before, after *runtime.MemStats) {
	if !enabled {
		return
	}
	dst.RunAllocs = after.Mallocs - before.Mallocs
	dst.RunAllocBytes = after.TotalAlloc - before.TotalAlloc
}

type compilerAdapter struct {
	cfg            Config
	inheritedMeta  map[string]any
	compileContext context.Context
}

func (a compilerAdapter) CompilePipeline(expr string) (action.Executable, error) {
	ctx := a.compileContext
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := compiler.CompileAction(
		a.cfg.Resolver, a.cfg.Directives, a.cfg.Modifiers,
		a.cfg.Operators, a.cfg.Primaries, a.cfg.CompileOpts...,
	).Do(ctx, compiler.CompileReq{Source: expr, Name: "<child>", InheritedMeta: a.inheritedMeta})
	if err != nil {
		return nil, err
	}
	exec, ok := res.Program.(action.Executable)
	if !ok {
		return nil, errors.New("runner: compiled child is not Executable")
	}
	return exec, nil
}

func SplitPipelineModifiers(table *compiler.ModifierTable, mods []string) (wrapper, body []string) {
	if len(mods) == 0 {
		return nil, nil
	}
	for _, raw := range mods {
		if table == nil {
			wrapper = append(wrapper, raw)
			continue
		}
		name := compiler.ModifierName(raw)
		if m, ok := table.ByName(name); ok && m.Inheritable {
			body = append(body, raw)
			continue
		}
		wrapper = append(wrapper, raw)
	}
	return wrapper, body
}

// SplitPipelineModifierValues mirrors SplitPipelineModifiers while retaining
// native typed values and quoted-literal metadata.
func SplitPipelineModifierValues(table *compiler.ModifierTable, mods []compiler.ModifierValue) (wrapper, body []compiler.ModifierValue) {
	for _, value := range mods {
		if table != nil {
			if modifier, ok := table.ByName(compiler.ModifierName(value.Raw)); ok && modifier.Inheritable {
				body = append(body, value)
				continue
			}
		}
		wrapper = append(wrapper, value)
	}
	return wrapper, body
}

type SourcedModifier struct {
	Raw    string
	Source compiler.ModifierSource
}

func SplitPipelineModifiersWithSources(
	table *compiler.ModifierTable,
	mods []string,
	sources []compiler.ModifierSource,
) (wrapper, body []SourcedModifier) {
	for i, raw := range mods {
		src := compiler.ModifierSource{Kind: "pipeline"}
		if i < len(sources) {
			src = sources[i]
		}
		entry := SourcedModifier{Raw: raw, Source: src}
		if table != nil {
			if mod, ok := table.ByName(compiler.ModifierName(raw)); ok && mod.Inheritable {
				body = append(body, entry)
				continue
			}
		}
		wrapper = append(wrapper, entry)
	}
	return wrapper, body
}
