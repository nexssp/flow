package runner

import (
	"context"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"

	"github.com/nexssp/flow/compiler"
)

// generatedPolicyServicesKey carries the PolicyServices configured for the
// current ExecuteGeneratedProgram call. Generated action graphs are built
// once at init, before any execution context exists, so host backends
// cannot be bound at build time; they are resolved from the context on
// every modifier application instead. This mirrors
// generatedIdempotencyStoreKey for the idempotency store.
var generatedPolicyServicesKey = xctx.NewKey[PolicyServices]("flow.runner.generated-policy-services")

// generatedBreakerRegistryKey carries the process-local circuit-breaker
// registry configured for the current execution. It is separate from
// PolicyServices because the registry is per-execution state: a nil
// registry must fall back to the graph's init-time registry (today's
// behavior), while a configured one replaces it for this execution.
var generatedBreakerRegistryKey = xctx.NewKey[*action.CircuitBreakerRegistry]("flow.runner.generated-breaker-registry")

// generatedPolicyServicesFromContext returns the services bound by
// ExecuteGeneratedProgram, or the zero value when none were bound
// (direct DoAny calls outside the generated-program entry point).
func generatedPolicyServicesFromContext(ctx context.Context) PolicyServices {
	if services, ok := generatedPolicyServicesKey.From(ctx); ok {
		return services
	}
	return PolicyServices{}
}

// SagaJournalFromContext returns the saga journal bound for this
// execution. Both runners bind it through compiler.WithSagaJournal
// (the generated path in withGeneratedPolicyServices, the source path
// in withExecutionContextUsingCompiler), so saga blocks on both paths
// resolve the host journal identically. Nil means sagas run
// in-memory only.
func SagaJournalFromContext(ctx context.Context) action.SagaJournal {
	return compiler.SagaJournalFromContext(ctx)
}

// withGeneratedPolicyServices binds the configured services and breaker
// registry for one execution. Binding is per-slot with fallback, matching
// the idempotency scope's nested-execution rule: a field the inner
// execution leaves unset keeps the outer execution's value. In
// particular a registry-only inner execution sets only the registry key
// and leaves outer backends untouched, and a backend configured at
// either level still wins over a registry at the other level (see
// generatedBreakerBackend resolution order).
func withGeneratedPolicyServices(ctx context.Context, cfg GeneratedConfig) context.Context {
	if cfg.CircuitBreakerRegistry != nil {
		ctx = generatedBreakerRegistryKey.With(ctx, cfg.CircuitBreakerRegistry)
	}
	if cfg.hasPolicyBackends() {
		// Merge per slot onto any outer binding: a field this execution
		// leaves unset keeps the outer execution's backend instead of
		// being wiped by wholesale struct replacement.
		merged := generatedPolicyServicesFromContext(ctx)
		if cfg.RateLimiter != nil {
			merged.RateLimiter = cfg.RateLimiter
		}
		if layers := cfg.hostCacheLayers(); len(layers) > 0 {
			merged.CacheLayers = layers
		}
		if cfg.CircuitBreakerBackend != nil {
			merged.CircuitBreakerBackend = cfg.CircuitBreakerBackend
		}
		if cfg.Mutex != nil {
			merged.Mutex = cfg.Mutex
		}
		if cfg.FencedMutex != nil {
			merged.FencedMutex = cfg.FencedMutex
		}
		if cfg.TxRunner != nil {
			merged.TxRunner = cfg.TxRunner
		}
		if cfg.SagaJournal != nil {
			merged.SagaJournal = cfg.SagaJournal
			// Saga blocks resolve the journal via the compiler key
			// (extensions/syntax cannot import runner). An inner
			// execution that leaves it unset keeps the outer binding.
			ctx = compiler.WithSagaJournal(ctx, cfg.SagaJournal)
		}
		ctx = generatedPolicyServicesKey.With(ctx, merged)
	}
	return ctx
}
