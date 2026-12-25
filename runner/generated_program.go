package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/observe"
	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/compiler/secret"
	flowevents "github.com/nexssp/flow/extensions/events"
)

var generatedJournalKey = xctx.NewKey[action.Journal]("flow.runner.generated-journal")

// ErrPrecompiledRuntimeCompilation is returned when a generated executable
// requests a Flow child pipeline that was not compiled into its Kernel graph.
var ErrPrecompiledRuntimeCompilation = errors.New("runner: runtime Flow pipeline compilation is unavailable in a precompiled executable; compile child pipelines into the build-time source or use the source runner")

type generatedPipelineCompiler struct{}

func (generatedPipelineCompiler) CompilePipeline(string) (action.Executable, error) {
	return nil, ErrPrecompiledRuntimeCompilation
}

func withGeneratedExecutionContext(ctx context.Context, cfg GeneratedConfig, resolver compiler.CapabilityResolver, meta map[string]any) context.Context {
	ctx = compiler.WithExpressionMemoryBudget(ctx, cfg.ExpressionMemoryBudget)
	ctx = flowevents.InstallPublisher(ctx, meta)
	if cfg.secretScrubber != nil {
		ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	}
	ctx = contracts.WithCompiler(ctx, generatedPipelineCompiler{})
	ctx = contracts.WithActionResolver(ctx, resolver)
	return contracts.WithFileResolver(ctx, cfg.FileResolver)
}

// NewGeneratedAction creates a static Kernel leaf that resolves its runtime
// capability through the normal per-execution resolver. It does not parse or
// compile Flow source.
func NewGeneratedAction(name string, position GeneratedPosition) action.AnyAction {
	return newGeneratedAction(name, position, nil)
}

// NewGeneratedActionWithInput invokes the resolved action with a fresh value
// produced by valueFactory, replacing the incoming pipeline value.
func NewGeneratedActionWithInput(
	name string,
	position GeneratedPosition,
	valueFactory func() any,
) action.AnyAction {
	return newGeneratedAction(name, position, func(any, action.AnyAction) (any, error) {
		if valueFactory == nil {
			return nil, fmt.Errorf("generated action %q has no direct-input factory", name)
		}
		return valueFactory(), nil
	})
}

// NewGeneratedActionWithArguments overlays a fresh literal argument map onto
// the current input using Flow's normal request semantics. Input-isolated
// actions receive only the explicit arguments.
func NewGeneratedActionWithArguments(
	name string,
	position GeneratedPosition,
	argumentsFactory func() map[string]any,
) action.AnyAction {
	return newGeneratedAction(name, position, func(input any, resolved action.AnyAction) (any, error) {
		if argumentsFactory == nil {
			return nil, fmt.Errorf("generated action %q has no argument factory", name)
		}
		arguments := argumentsFactory()
		request := compiler.MergeActionArguments(input, arguments, compiler.ActionInputIsolated(resolved))
		return request, nil
	})
}

// NewGeneratedLiteral creates a Kernel step that returns a fresh literal value
// on each execution. Fresh containers prevent one run's action mutations from
// affecting the next run.
func NewGeneratedLiteral(position GeneratedPosition, valueFactory func() any) action.AnyAction {
	return action.New("literal", func(ctx context.Context, input any) (any, error) {
		if valueFactory == nil {
			return nil, newGeneratedActionError(position, errors.New("generated literal has no value factory"))
		}
		invoke := func(context.Context, any) (any, error) { return valueFactory(), nil }
		return invokeGeneratedAction(ctx, position, "literal", input, invoke)
	}).Build()
}

// NewGeneratedBoundAction wraps an immutable action that is constructed as
// part of the generated program rather than resolved from a runtime bundle.
func NewGeneratedBoundAction(name string, position GeneratedPosition, bound action.AnyAction) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		if bound == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated action %q has no bound implementation", name))
		}
		boundForRun := bound
		if resolver, ok := contracts.ActionResolverFromContext(ctx).(*executionResolver); ok {
			boundForRun = bound.CloneWithHooks(resolver.hooks...)
		}
		invoke := func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, boundForRun, input)
		}
		return invokeGeneratedAction(ctx, position, name, input, invoke)
	}).Build()
}

func newGeneratedAction(
	name string,
	position GeneratedPosition,
	requestFactory func(any, action.AnyAction) (any, error),
) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		resolver := contracts.ActionResolverFromContext(ctx)
		if resolver == nil {
			return nil, newGeneratedActionError(position, fmt.Errorf("generated action %q has no execution resolver", name))
		}
		resolved, ok := resolver.Action(name)
		if !ok {
			return nil, newGeneratedActionError(position, fmt.Errorf("action %q is not registered in this generated executable", name))
		}

		request := input
		if requestFactory != nil {
			var err error
			request, err = requestFactory(input, resolved)
			if err != nil {
				return nil, newGeneratedActionError(position, err)
			}
		}
		invoke := func(ctx context.Context, input any) (any, error) {
			return action.InvokeAny(ctx, resolved, input)
		}
		return invokeGeneratedAction(ctx, position, name, request, invoke)
	}).Build()
}

func invokeGeneratedAction(
	ctx context.Context,
	position GeneratedPosition,
	name string,
	input any,
	invoke func(context.Context, any) (any, error),
) (any, error) {
	if journal, ok := generatedJournalKey.From(ctx); ok && journal != nil {
		stepName := fmt.Sprintf("%s|%s", position.String(), name)
		invoke = runnerStepMiddleware(journal, stepName)(invoke)
	}
	output, err := invoke(ctx, input)
	if err != nil && position.Line > 0 {
		return nil, newGeneratedActionError(position, err)
	}
	return output, err
}

// GeneratedProgram is the source-free runtime descriptor for a generated Flow
// executable. Its Kernel action graph is immutable and reused across executions.
// SourceHash binds durable state and approval resumes to exactly that build.
type GeneratedProgram struct {
	sourceName string
	sourceHash string
	meta       map[string]any
	program    action.AnyAction
}

// NewGeneratedProgram validates a source-free descriptor and applies configured
// pipeline wrappers once to the already-generated Kernel action graph. Metadata
// must contain runtime metadata only; Flow AST and source text are not retained.
func NewGeneratedProgram(
	sourceName, sourceHash string,
	meta map[string]any,
	program action.AnyAction,
	pipelineWrappers ...compiler.PipelineWrapFunc,
) (GeneratedProgram, error) {
	if strings.TrimSpace(sourceName) == "" {
		return GeneratedProgram{}, errors.New("runner: generated program source name is required")
	}
	decoded, err := hex.DecodeString(sourceHash)
	if err != nil || len(decoded) != sha256.Size {
		return GeneratedProgram{}, errors.New("runner: generated program identity must be a 64-character SHA-256 hex digest")
	}
	if program == nil {
		return GeneratedProgram{}, errors.New("runner: generated Kernel action program is required")
	}
	metaSnapshot := maps.Clone(meta)
	wrapped := program
	for _, wrap := range pipelineWrappers {
		if wrap == nil {
			continue
		}
		next, err := wrap(metaSnapshot, wrapped)
		if err != nil {
			return GeneratedProgram{}, fmt.Errorf("runner: wrap generated Kernel program: %w", err)
		}
		if next != nil {
			wrapped = next
		}
	}
	return GeneratedProgram{
		sourceName: sourceName,
		sourceHash: strings.ToLower(sourceHash),
		meta:       metaSnapshot,
		program:    wrapped,
	}, nil
}

// SourceName returns the logical source name retained for diagnostics and
// durable identity. It does not expose source text.
func (p GeneratedProgram) SourceName() string { return p.sourceName }

// SourceHash returns the generated artifact's stable SHA-256 identity.
func (p GeneratedProgram) SourceHash() string { return p.sourceHash }

// Metadata returns a top-level snapshot of generated runtime metadata.
func (p GeneratedProgram) Metadata() map[string]any { return maps.Clone(p.meta) }

// ExecuteGeneratedProgram runs the prebuilt Kernel action graph through the
// normal runner lifecycle. Per-run hooks, capability clones, secret capture,
// observers, durability, providers, approvals, diagnostics, and shutdown remain
// scoped to this execution; the Kernel graph is never rebuilt here.
func ExecuteGeneratedProgram(ctx context.Context, cfg GeneratedConfig, program GeneratedProgram, payload map[string]any) (Execution, error) {
	if program.program == nil {
		return Execution{}, newGeneratedDiagnosticError(nil, errors.New("runner: generated program is not initialized"), "setup")
	}
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()
	ctx = secret.WithScrubber(ctx, cfg.secretScrubber)
	ctx, executionID, identityErr := ensureGeneratedExecutionIdentity(ctx, cfg)
	if identityErr != nil {
		return Execution{}, newGeneratedDiagnosticError(cfg.secretScrubber, identityErr, "setup")
	}
	ctx = generatedJournalKey.With(ctx, cfg.Journal)

	var runStartStats runtime.MemStats
	if cfg.MeasureAllocs {
		readMemStats(&runStartStats)
	}
	hooks := append([]action.AnyHook(nil), cfg.Hooks...)
	if cfg.EventSink != nil {
		hooks = append(hooks, observe.Hook(cfg.EventSink))
	}
	resolver, err := newExecutionResolverWithScrubber(cfg.Resolver, hooks, cfg.secretScrubber)
	if err != nil {
		result := Execution{ExecutionID: executionID, Meta: maps.Clone(program.meta), Resolver: cfg.Resolver}
		return result, newGeneratedDiagnosticError(cfg.secretScrubber, err, "generated program")
	}

	runtimeProgram := executionProgram{
		action:     program.program,
		meta:       maps.Clone(program.meta),
		resolver:   resolver,
		sourceName: program.sourceName,
		sourceHash: program.sourceHash,
	}
	result, runErr := executeProgramWithSourceHash(
		ctx, cfg, runtimeProgram, "", program.sourceHash, program.sourceName, payload,
		executionID, 0, nil, nil, &runStartStats, withGeneratedExecutionContext, generatedExecutionErrorHandler(cfg.secretScrubber),
	)
	if runErr != nil {
		return result, newGeneratedDiagnosticError(cfg.secretScrubber, runErr, "run")
	}
	return result, nil
}
