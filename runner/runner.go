package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/observe"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xfile"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	"github.com/nexssp/flow/compiler/secret"
	flowconsole "github.com/nexssp/flow/extensions/console"
)

// Config bundles all compiler tables, capability resolvers, and
// materializers for a run. It is passed explicitly to prevent mutable
// package-level state.
type Config struct {
	// PolicyServices carries the host-provided backends for generic
	// execution policies. Nil fields preserve today's process-local
	// defaults; set fields make the matching modifier distributed or
	// shared without any .nflow change. See PolicyServices.
	PolicyServices

	Resolver compiler.CapabilityResolver
	// FileResolver routes typed file references registered by bundles. BuildConfig
	// composes provider bindings and Execute exposes the resolver to actions.
	FileResolver  xfile.Resolver
	Directives    *compiler.DirectiveTable
	Modifiers     *compiler.ModifierTable
	Operators     *compiler.OperatorTable
	Primaries     *compiler.PrimaryExtensionTable
	Materializers []compiler.Materializer
	CompileOpts   []compiler.CompileOption
	// ExpressionMemoryBudget is Flow's per-VM estimated-allocation budget.
	// Zero uses compiler.DefaultExpressionMemoryBudget.
	ExpressionMemoryBudget uint
	// Journal, when non-nil, makes the completed top-level result and each
	// source-positioned capability call durable through Kernel's middleware.
	Journal action.Journal
	// IdempotencyStore replaces Kernel's default in-memory store for actions
	// carrying :idempotent. It may be the same object as Journal when the
	// backend implements both contracts.
	IdempotencyStore action.IdempotencyStore

	// Hooks are applied to every resolver action and to the top-level
	// program before execution. Callers that only want to see the
	// result set this to nil.
	Hooks []action.AnyHook

	secretScrubber *secret.Scrubber

	// EventSink, when non-nil, is wrapped by observe.Hook and appended
	// to Hooks. Both paths end up on the execution-local resolver's
	// actions; use either, or both.
	EventSink observe.Sink

	// MeasureAllocs wraps the compile and run phases of Execute with
	// MemStats deltas so callers can attribute allocations to the
	// compiler versus the runtime. ReadMemStats triggers a brief
	// stop-the-world pause; leave false on production hot paths. This
	// mirrors the same precedent as CompileDuration and RunDuration:
	// Execute already reports per-phase diagnostics, and this is the
	// allocation counterpart.
	MeasureAllocs bool

	// ArgSchemas is the merged per-action argument schema published by
	// every mounted bundle. It is exposed so diagnostics (nflow lint
	// today) can validate named capability references without building the
	// action graph. Build-time advisors are the runtime counterpart;
	// this field makes the same checks reachable from a pure parse.
	ArgSchemas map[string][]compiler.ArgFieldSpec
	// EventSpecs are bundle-owned descriptors mounted under their source aliases.
	EventSpecs []compiler.MountedEventSpec

	serviceProviders []contracts.ServiceProvider
}

// GeneratedConfig contains only runtime data for an already-generated Kernel
// program. It deliberately excludes Flow parser tables, compiler options, and
// source materializers.
type GeneratedConfig struct {
	// PolicyServices carries the same host-provided policy backends as
	// Config. Generated programs resolve them per execution through
	// context (see generated_policy.go), so one binary can serve many
	// hosts with different backends.
	PolicyServices

	Resolver               compiler.CapabilityResolver
	FileResolver           xfile.Resolver
	ExpressionMemoryBudget uint
	Journal                action.Journal
	IdempotencyStore       action.IdempotencyStore
	Hooks                  []action.AnyHook
	secretScrubber         *secret.Scrubber
	EventSink              observe.Sink
	MeasureAllocs          bool
	ArgSchemas             map[string][]compiler.ArgFieldSpec
	EventSpecs             []compiler.MountedEventSpec
	PipelineWrappers       []compiler.PipelineWrapFunc
	serviceProviders       []contracts.ServiceProvider
}

// PolicyServices bundles the host-provided backends for Flow's generic
// execution policies. Flow owns the syntax and wiring; implementations
// (Redis, Postgres, in-memory, ...) stay in their owning repositories
// and are injected here. Every field is optional: a nil field keeps
// the process-local default behavior exactly as before, so existing
// hosts and workflows are unaffected. Set a field once and every
// library using the matching modifier gets the shared backend
// automatically.
type PolicyServices struct {
	// RateLimiter, when non-nil, backs :rate_limit distributedly: the
	// declared requests-per-second/burst values are ignored and the
	// limiter's own admission policy applies, keyed by action name so
	// distinct actions keep distinct buckets. Nil keeps the
	// process-local token bucket.
	RateLimiter action.RateLimiter

	// CacheLayers, when non-empty, become the layers for actions
	// carrying :cache. On both paths the non-nil layers are the only
	// layers consulted (nil entries are ignored; a nil-only slice is
	// equivalent to unset): there is no implicit local fallback once
	// host layers are configured, so one host's values can never leak
	// into another host sharing the same generated graph. Hosts that
	// want an L1+L2 stack put their own per-host memory layer first.
	// Layers must be safe for concurrent use; the value type is any
	// (Flow actions are any/any), so implementations should tolerate
	// JSON-shaped values.
	CacheLayers []action.CacheLayer[any]

	// CircuitBreakerBackend, when non-nil, stores breaker state for
	// :circuit_breaker actions instead of the process-local registry,
	// so the breaker holds across replicas. Threshold/reset come from
	// explicit DSL parameters (":circuit_breaker(threshold=3,
	// reset=10s)") when present, falling back to the normalized
	// defaults (failure threshold 5, reset 30s); generated programs
	// pass the threshold/reset compiled into the graph, where
	// @require-configured settings sit underneath the DSL parameters.
	CircuitBreakerBackend action.CircuitBreakerBackend

	// CircuitBreakerRegistry, when non-nil, is the process-local breaker
	// registry shared by every compiled action in this host. Nil
	// allocates a fresh registry per compilation (today's behavior).
	// Ignored when CircuitBreakerBackend is set.
	CircuitBreakerRegistry *action.CircuitBreakerRegistry

	// Mutex, when non-nil, backs :exclusive/:leader with plain
	// (unfenced) kernel locks — used only when FencedMutex is unset.
	// When both lock slots are nil the modifiers fall back to the
	// kernel's process-local MemoryFencedMutex.
	Mutex action.Mutex

	// FencedMutex, when non-nil, backs :exclusive/:leader with
	// ownership-checked leases (kernel ExclusiveFenced /
	// LeaderOnlyFenced, renewed while the action runs). Preferred
	// over Mutex when both are set.
	FencedMutex action.FencedMutex

	// TxRunner backs :transactional. There is no local fallback:
	// the source runner rejects :transactional at compile time and
	// the generated runner fails the call with a descriptive error
	// when this slot is unset.
	TxRunner action.TxRunner

	// HistorySink, when non-nil, receives one record per action
	// execution (history wiring is a later step; the slot reserves the
	// generic shape now so hosts can be written against it).
	// HistorySink is generic over any/any because Flow actions are.
	HistorySink action.HistorySink[any, any]

	// SagaJournal, when non-nil, persists saga progress (Step 8):
	// a `saga { ... }` block appends step events keyed by the
	// execution ID in context, and a later call with the same
	// execution ID resumes after the completed steps instead of
	// re-running them. Nil keeps sagas in-memory only — they still
	// execute and compensate, they just do not survive a restart.
	SagaJournal action.SagaJournal

	// DrainSupervisor, when non-nil, will guard action execution during
	// host shutdown. Reserved in Step 1: nothing consumes it yet.
	DrainSupervisor *action.DrainSupervisor
}

// Opts controls execution options for a single runner invocation.
type Opts struct {
	Verbosity int
	// VerboseToStderr keeps the workflow result on Stdout while sending verbose
	// diagnostics and execution traces to Stderr.
	VerboseToStderr bool
	// Info describes the source without executing it. Direct RunSource callers
	// receive human-readable info on Stdout; the CLI handles --info separately.
	Info    bool
	Asserts []string
	// ApprovalToken grants the named @approval gates, or all gates when set to
	// "all". The caller is responsible for authenticating the approver.
	ApprovalToken string
	// ExecutionID can be set when a run must resume or replay against the same
	// durable journal. An empty value lets the runner generate a new ID.
	ExecutionID string
	// JournalDir opens a FileJournal for this invocation. When omitted, the
	// caller may still provide a journal directly in Config.
	JournalDir string
	Stdout     io.Writer
	Stderr     io.Writer
}

// Run executes a .nflow file from disk.
func Run(ctx context.Context, cfg Config, path string, payload map[string]any, opts Opts) int {
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	src, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "❌ read: %v\n", err)
		return 1
	}

	return RunSource(ctx, cfg, string(src), path, payload, opts)
}

// RunSource executes workflow DSL directly from in-memory text.
//
// It is a thin wrapper over Execute: it handles --info, conditionally installs
// the observer, prints the result, and evaluates @assert: directives.
// Every other piece of orchestration lives in Execute so the same
// pipeline runs across cli, selftest, and embedded binaries.
func RunSource(ctx context.Context, cfg Config, src, name string, payload map[string]any, opts Opts) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	verboseOutput := stdout
	if opts.VerboseToStderr {
		verboseOutput = stderr
	}
	if opts.ApprovalToken != "" {
		ctx = xctx.WithApprovalToken(ctx, opts.ApprovalToken)
	}
	ctx = compiler.WithExpressionMemoryBudget(ctx, cfg.ExpressionMemoryBudget)
	ctx = flowconsole.WithStderrWriter(ctx, stderr)

	if opts.Info {
		return printSourceInfo(ctx, cfg, src, name, stdout, stderr)
	}
	journal, exitCode := configureRunSourceJournal(&cfg, opts.JournalDir, stderr)
	if exitCode != 0 {
		return exitCode
	}
	if journal != nil {
		defer func() {
			if err := journal.Close(); err != nil {
				fmt.Fprintf(stderr, "❌ journal close: %v\n", err)
			}
		}()
	}
	if opts.ExecutionID != "" && cfg.Journal == nil {
		fmt.Fprintln(stderr, "❌ run: --execution-id requires a durable journal; set --journal-dir or runner.Config.Journal")
		return 2
	}
	if opts.ExecutionID != "" {
		ctx = xctx.WithExecutionID(ctx, opts.ExecutionID)
	}

	var observer *Observer
	if opts.Verbosity >= 1 {
		observer = NewObserver(verboseOutput, opts.Verbosity)
		cfg.Hooks = append(cfg.Hooks, observer.Hook())
	}
	if cfg.secretScrubber == nil {
		cfg.secretScrubber = secret.NewScrubber()
	}
	defer cfg.secretScrubber.Clear()

	var asserts []string
	var positions []compiler.Position
	ex, err := executeWithCompileMetadataHook(ctx, cfg, src, name, payload, func(runCfg *Config, meta map[string]any) {
		asserts, positions = CollectAsserts(meta, opts.Asserts)
		observer = installObserverForActionAssertions(runCfg, observer, verboseOutput, opts.Verbosity, asserts)
	})
	total := ex.CompileDuration + ex.RunDuration
	if cfg.Journal != nil && ex.ExecutionID != "" {
		fmt.Fprintf(stderr, "Execution ID: %s\n", ex.ExecutionID)
	}

	if err != nil {
		return reportRunSourceError(ex, err, src, name, stderr, observer, opts.Verbosity)
	}

	printRunSourceSuccess(ex, stdout, verboseOutput, opts.Verbosity, opts.VerboseToStderr, observer)

	var actions []string
	actionHistoryComplete := true
	if observer != nil {
		actions = observer.ActionNames()
		actionHistoryComplete = observer.ActionNamesComplete()
	}
	return RunAssertionsContextWithExpressionCompilerAndActionHistory(
		ctx,
		stderr,
		ex.Output,
		total.Milliseconds(),
		actions,
		actionHistoryComplete,
		asserts,
		positions,
		compiler.ExpressionCompilerFromMeta(ex.Meta),
		opts.Verbosity,
		compiler.SymbolsFromMeta(ex.Meta),
	)
}

func installObserverForActionAssertions(cfg *Config, observer *Observer, output io.Writer, verbosity int, asserts []string) *Observer {
	if observer != nil || !AssertionsReferenceActionHistory(asserts) {
		return observer
	}
	observer = NewObserver(output, verbosity)
	cfg.Hooks = append(cfg.Hooks, observer.Hook())
	return observer
}

func printRunSourceSuccess(ex Execution, stdout, verboseOutput io.Writer, verbosity int, verboseToStderr bool, observer *Observer) {
	var summary runSummaryObserver
	if observer != nil {
		summary = observer
	}
	printRunSuccess(ex, stdout, verboseOutput, verbosity, verboseToStderr, false, summary)
}

func reportRunSourceError(ex Execution, err error, src, name string, stderr io.Writer, observer *Observer, verbosity int) int {
	var summary runSummaryObserver
	if observer != nil {
		summary = observer
	}
	return reportRunError(ex, err, stderr, summary, verbosity,
		func(useColor bool) string { return FormatErrorDetail(err, src, name, useColor) },
		func() string { return FormatErrorTrace(err) })
}

func configureRunSourceJournal(cfg *Config, journalDir string, stderr io.Writer) (journal *FileJournal, exitCode int) {
	journalSlot, idempotencyStore, fileJournal, exitCode := configureRunJournal(cfg.Journal, cfg.IdempotencyStore, journalDir, stderr, "runner.Config")
	cfg.Journal, cfg.IdempotencyStore = journalSlot, idempotencyStore
	return fileJournal, exitCode
}

func configureGeneratedRunJournal(cfg *GeneratedConfig, journalDir string, stderr io.Writer) (journal *FileJournal, exitCode int) {
	journalSlot, idempotencyStore, fileJournal, exitCode := configureRunJournal(cfg.Journal, cfg.IdempotencyStore, journalDir, stderr, "runner.GeneratedConfig")
	cfg.Journal, cfg.IdempotencyStore = journalSlot, idempotencyStore
	return fileJournal, exitCode
}

func configureRunJournal(journalSlot action.Journal, idempotencySlot action.IdempotencyStore, journalDir string, stderr io.Writer, configName string) (action.Journal, action.IdempotencyStore, *FileJournal, int) {
	if journalDir == "" {
		return journalSlot, idempotencySlot, nil, 0
	}
	if journalSlot != nil {
		fmt.Fprintf(stderr, "❌ run: --journal-dir cannot be combined with a journal already set in %s.Journal\n", configName)
		return journalSlot, idempotencySlot, nil, 2
	}
	journal, err := NewFileJournal(journalDir)
	if err != nil {
		fmt.Fprintf(stderr, "❌ journal: %v\n", err)
		return journalSlot, idempotencySlot, nil, 2
	}
	journalSlot = journal
	if idempotencySlot == nil {
		idempotencySlot = journal
	}
	return journalSlot, idempotencySlot, journal, 0
}

func printSourceInfo(ctx context.Context, cfg Config, src, name string, stdout, stderr io.Writer) int {
	clean, meta, err := compiler.Preprocess(ctx, cfg.Directives, src, name)
	if err != nil {
		fmt.Fprintf(stderr, "❌ preprocess: %s\n", formatSourceInfoError(err, src, name))
		return 1
	}
	ast, parseErr := compiler.NewParserWithFileOffset(
		ctx, cfg.Operators, cfg.PrimariesFor(meta), clean, name, 0,
	).Parse()
	if parseErr != nil {
		fmt.Fprintf(stderr, "❌ parse: %s\n", formatSourceInfoError(parseErr, src, name))
		return 1
	}
	return PrintInfo(stdout, name, src, meta, ast)
}

func formatSourceInfoError(err error, src, name string) string {
	if _, ok := compiler.PositionOf(err); !ok {
		return err.Error()
	}
	return FormatErrorDetail(err, src, name, false)
}

// CollectAsserts combines source assertions with caller-supplied assertions and positions.
//
//nolint:gocritic // Positional slice returns keep this assertion helper concise.
func CollectAsserts(meta map[string]any, extra []string) ([]string, []compiler.Position) {
	var out []string
	var positions []compiler.Position
	if list, ok := meta["asserts"].([]string); ok {
		sourcePositions, _ := meta["asserts.positions"].([]compiler.Position)
		for i, assertion := range list {
			if assertion == "" {
				continue
			}
			out = append(out, assertion)
			if i < len(sourcePositions) {
				positions = append(positions, sourcePositions[i])
			} else {
				positions = append(positions, compiler.Position{})
			}
		}
	}
	for _, assertion := range extra {
		if assertion == "" {
			continue
		}
		out = append(out, assertion)
		positions = append(positions, compiler.Position{})
	}
	return out, positions
}

func formatOutput(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}
