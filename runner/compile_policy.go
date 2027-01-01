package runner

import (
	"context"
	"strings"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/requestkey"
)

func compileOptsWithRunnerPolicies(cfg Config) []compiler.CompileOption {
	options := append([]compiler.CompileOption(nil), cfg.CompileOpts...)
	advisors := make([]compiler.AtomAdviseFunc, 0, 2)
	if cfg.Journal != nil || cfg.IdempotencyStore != nil {
		advisors = append(advisors, runnerAtomAdvisor(cfg.Journal, cfg.IdempotencyStore))
	}
	if services := cfg.PolicyServices; services.hasActivePolicies() {
		advisors = append(advisors, policyServicesAdvisor(services))
	}
	if len(advisors) == 0 {
		return options
	}
	return append(options, compiler.WithAtomAdvisors(advisors...))
}

// hasActivePolicies reports whether any slot is consumed today. Reserved
// slots (Mutex, FencedMutex, TxRunner, HistorySink, DrainSupervisor)
// deliberately do not activate the advisor until a modifier consumes them.
func (s PolicyServices) hasActivePolicies() bool {
	return s.hasPolicyBackends() || s.CircuitBreakerRegistry != nil
}

// hasPolicyBackends reports whether a slot that is bound into the
// execution context for generated programs is set. CircuitBreakerRegistry
// is deliberately excluded: it travels under its own context key, so a
// registry-only inner execution must not replace (and thereby wipe) the
// outer execution's backends. See withGeneratedPolicyServices.
func (s PolicyServices) hasPolicyBackends() bool {
	return s.RateLimiter != nil || len(s.hostCacheLayers()) > 0 ||
		s.CircuitBreakerBackend != nil
}

// hostCacheLayers returns the configured cache layers with nil entries
// removed. A layers slice containing only nils is equivalent to no host
// layers at all. When no entry is nil the configured slice is returned
// as-is (no copy), since this runs on the generated cache hot path.
func (s PolicyServices) hostCacheLayers() []action.CacheLayer[any] {
	hasNil := false
	for _, layer := range s.CacheLayers {
		if layer == nil {
			hasNil = true
			break
		}
	}
	if !hasNil {
		return s.CacheLayers
	}
	layers := make([]action.CacheLayer[any], 0, len(s.CacheLayers))
	for _, layer := range s.CacheLayers {
		if layer != nil {
			layers = append(layers, layer)
		}
	}
	return layers
}

// breakerBackend returns the backend :circuit_breaker should use: the
// explicit distributed backend when set, otherwise the host registry
// (a registry satisfies the backend contract). Nil means the resilience
// bundle's own registry keeps handling the modifier.
func (s PolicyServices) breakerBackend() action.CircuitBreakerBackend {
	if s.CircuitBreakerBackend != nil {
		return s.CircuitBreakerBackend
	}
	if s.CircuitBreakerRegistry != nil {
		return s.CircuitBreakerRegistry
	}
	return nil
}

// policyServicesAdvisor rewrites source modifiers so host backends apply:
// :rate_limit becomes distributed, :cache gains the host layers, and
// :circuit_breaker moves from the resilience bundle's process-local
// registry to the host backend (or, when only a registry was supplied,
// to that registry).
//
// It makes ONE pass over the atom's modifiers in declaration order
// (the single-sourced order from Step 2 / D2): each host-backed policy
// is installed at the position where it was declared, relative to the
// other host-backed policies. Policies without a host slot stay in
// the modifier list for the later table/adviser phases. For metadata
// modifiers that ordering is semantically irrelevant, but for
// non-host policy modifiers (:timeout, :retry, :concurrency, :dedup,
// :coalesce, :idempotent, :auth, and :rate_limit/:cache/
// :circuit_breaker without a configured backend) the relative order
// against host-backed policies can still differ from the precompiled
// runner until those run in the same single pass (Step 6). What is
// guaranteed today: the relative order of the host-backed policies
// among themselves matches the precompiled runner exactly.
//
// Duplicate :rate_limit/:cache/:circuit_breaker modifiers are rejected
// here with the same "not repeatable" error the core/resilience
// modifiers produce when no host backend is configured, so installing a
// backend never silently turns a compile error into stacked middleware.
// Value validation uses the shared descriptor parsers in compiler, so
// the messages match the no-backend path.
func policyServicesAdvisor(services PolicyServices) compiler.AtomAdviseFunc {
	return func(atom *compiler.Atom, builder *action.Builder[any, any]) error {
		rewrite := policyServicesRewrite{
			services: services,
			layers:   services.hostCacheLayers(),
			backend:  services.breakerBackend(),
			seen:     make(map[string]struct{}),
		}
		remaining := make([]string, 0, len(atom.Modifiers))
		var remainingValues []compiler.ModifierValue
		if atom.ModifierValues != nil {
			remainingValues = make([]compiler.ModifierValue, 0, len(atom.ModifierValues))
		}
		var remainingSources []compiler.ModifierSource
		if atom.ModifierSources != nil {
			remainingSources = make([]compiler.ModifierSource, 0, len(atom.ModifierSources))
		}
		keep := func(i int, raw string) {
			remaining = append(remaining, raw)
			if i < len(atom.ModifierValues) && remainingValues != nil {
				remainingValues = append(remainingValues, atom.ModifierValues[i])
			}
			if i < len(atom.ModifierSources) && remainingSources != nil {
				remainingSources = append(remainingSources, atom.ModifierSources[i])
			}
		}
		for i, raw := range atom.Modifiers {
			name, value := compiler.SplitModifierValue(raw)
			var params map[string]string
			if i < len(atom.ModifierValues) {
				params = atom.ModifierValues[i].Params
			}
			consumed, err := rewrite.consume(atom, builder, name, value, params)
			if err != nil {
				return err
			}
			if !consumed {
				keep(i, raw)
			}
		}
		atom.Modifiers = remaining
		atom.ModifierValues = remainingValues
		atom.ModifierSources = remainingSources
		return nil
	}
}

type policyServicesRewrite struct {
	services PolicyServices
	layers   []action.CacheLayer[any]
	backend  action.CircuitBreakerBackend
	seen     map[string]struct{}
}

func (r *policyServicesRewrite) consume(atom *compiler.Atom, builder *action.Builder[any, any], name, value string, params map[string]string) (bool, error) {
	switch name {
	case "rate_limit":
		return r.consumeRateLimit(atom, builder, value, params)
	case "cache":
		return r.consumeCache(atom, builder, value, params)
	case "circuit_breaker":
		return r.consumeCircuitBreaker(atom, builder, value, params)
	default:
		return false, nil
	}
}

func (r *policyServicesRewrite) markConsumed(atom *compiler.Atom, name string) error {
	if _, dup := r.seen[name]; dup {
		return compiler.SourceError(atom.Pos, "modifier :%s is not repeatable", name)
	}
	r.seen[name] = struct{}{}
	return nil
}

func (r *policyServicesRewrite) consumeRateLimit(atom *compiler.Atom, builder *action.Builder[any, any], value string, params map[string]string) (bool, error) {
	if r.services.RateLimiter == nil {
		return false, nil
	}
	if err := r.markConsumed(atom, "rate_limit"); err != nil {
		return false, err
	}
	// This advisor consumes :rate_limit before the modifier table's
	// parameter validation runs, so parenthesized parameters must be
	// rejected here through the same SSOT rule instead of being
	// silently dropped.
	if err := compiler.ValidateModifierParams("rate_limit", params); err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :rate_limit: %v", err)
	}
	if _, err := compiler.ParseModifierRateLimit(value); err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :rate_limit: %v", err)
	}
	actionName := atom.Name
	builder.RateLimitDistributed(r.services.RateLimiter, func(context.Context) string {
		return actionName
	})
	return true, nil
}

func (r *policyServicesRewrite) consumeCache(atom *compiler.Atom, builder *action.Builder[any, any], value string, params map[string]string) (bool, error) {
	if len(r.layers) == 0 {
		return false, nil
	}
	if err := r.markConsumed(atom, "cache"); err != nil {
		return false, err
	}
	// Same no-silent-drop rule as consumeRateLimit: :cache accepts no
	// parenthesized parameters today (the B5 key-expression form is
	// deferred), so any parameter is rejected here instead of being
	// dropped when the host layers consume the modifier.
	if err := compiler.ValidateModifierParams("cache", params); err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :cache: %v", err)
	}
	ttl, err := compiler.ParseModifierDuration("cache", value)
	if err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :cache: %v", err)
	}
	// Kernel's Cache uses only the given layers when any are supplied
	// (its default memory layer applies only with none), so passing the
	// host layers here makes them the cache layers. Consuming :cache
	// prevents modifiers_core from stacking a second Cache middleware
	// (double singleflight, double handler execution on miss) on top.
	builder.Cache(ttl, requestkey.Default, r.layers...)
	return true, nil
}

func (r *policyServicesRewrite) consumeCircuitBreaker(atom *compiler.Atom, builder *action.Builder[any, any], value string, params map[string]string) (bool, error) {
	if r.backend == nil {
		return false, nil
	}
	if err := r.markConsumed(atom, "circuit_breaker"); err != nil {
		return false, err
	}
	key := strings.TrimSpace(value)
	if key == "" {
		key = atom.Name
	}
	if key == "" {
		return false, compiler.SourceError(atom.Pos, "modifier :circuit_breaker requires an action name when no key is supplied")
	}
	// Explicit DSL parameters (":circuit_breaker(threshold=3,
	// reset=10s)") override the kernel defaults; omitted parameters
	// keep them via Normalized, matching the resilience bundle and
	// the precompiled runner for the same source.
	breakerParams, err := compiler.ParseModifierCircuitBreakerParams(params)
	if err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :circuit_breaker: %v", err)
	}
	cfg := action.CircuitBreakerConfig{
		FailureThreshold: breakerParams.Threshold,
		ResetTimeout:     breakerParams.ResetTimeout,
	}.Normalized()
	if err := builder.ApplyResilience(action.ResilienceConfig{
		CircuitBreakerBackend: &action.CircuitBreakerBackendConfig{
			Backend: r.backend,
			Key:     key,
			Config:  cfg,
		},
	}); err != nil {
		return false, compiler.SourceError(atom.Pos, "modifier :circuit_breaker: %v", err)
	}
	// Consuming the modifier keeps the resilience bundle advisor (which
	// runs after this one) from also installing its breaker.
	return true, nil
}
