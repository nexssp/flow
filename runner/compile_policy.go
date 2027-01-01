package runner

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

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
// to that registry). It runs before bundle advisors
// (compileOptsWithRunnerPolicies precedes bundle options), so the
// policies it installs precede modifiers applied later by
// modifiers_core/resilience regardless of declaration order; making
// modifier application order single-sourced is Step 2 (D2).
//
// Duplicate :rate_limit/:cache/:circuit_breaker modifiers are rejected
// here with the same "not repeatable" error the core/resilience
// modifiers produce when no host backend is configured, so installing a
// backend never silently turns a compile error into stacked middleware.
func policyServicesAdvisor(services PolicyServices) compiler.AtomAdviseFunc {
	return func(atom *compiler.Atom, builder *action.Builder[any, any]) error {
		if services.RateLimiter != nil {
			if err := consumeRateLimitModifier(atom, builder, services.RateLimiter); err != nil {
				return err
			}
		}
		if layers := services.hostCacheLayers(); len(layers) > 0 {
			if err := consumeCacheModifier(atom, builder, layers); err != nil {
				return err
			}
		}
		if backend := services.breakerBackend(); backend != nil {
			if err := consumeBreakerModifier(atom, builder, backend); err != nil {
				return err
			}
		}
		return nil
	}
}

// modifierOccurrences returns the indexes of every modifier named name.
func modifierOccurrences(atom *compiler.Atom, name string) []int {
	var indexes []int
	for i, raw := range atom.Modifiers {
		modifierName, _, _ := strings.Cut(raw, "=")
		if modifierName == name {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

func rejectDuplicateModifier(atom *compiler.Atom, name string) error {
	return compiler.SourceError(atom.Pos, "modifier :%s is not repeatable", name)
}

func consumeRateLimitModifier(atom *compiler.Atom, builder *action.Builder[any, any], limiter action.RateLimiter) error {
	indexes := modifierOccurrences(atom, "rate_limit")
	if len(indexes) == 0 {
		return nil
	}
	if len(indexes) > 1 {
		return rejectDuplicateModifier(atom, "rate_limit")
	}
	_, value, _ := strings.Cut(atom.Modifiers[indexes[0]], "=")
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return compiler.SourceError(atom.Pos, "modifier :rate_limit expects a positive integer, got %q", value)
	}
	actionName := atom.Name
	builder.RateLimitDistributed(limiter, func(context.Context) string {
		return actionName
	})
	removeModifierAt(atom, indexes[0])
	return nil
}

func consumeCacheModifier(atom *compiler.Atom, builder *action.Builder[any, any], layers []action.CacheLayer[any]) error {
	indexes := modifierOccurrences(atom, "cache")
	if len(indexes) == 0 {
		return nil
	}
	if len(indexes) > 1 {
		return rejectDuplicateModifier(atom, "cache")
	}
	_, value, _ := strings.Cut(atom.Modifiers[indexes[0]], "=")
	ttl, err := parsePolicyDuration("cache", value)
	if err != nil {
		return compiler.SourceError(atom.Pos, "%v", err)
	}
	// Kernel's Cache uses only the given layers when any are supplied
	// (its default memory layer applies only with none), so passing the
	// host layers here makes them the cache layers. Stripping :cache
	// prevents modifiers_core from stacking a second Cache middleware
	// (double singleflight, double handler execution on miss) on top.
	builder.Cache(ttl, requestkey.Default, layers...)
	removeModifierAt(atom, indexes[0])
	return nil
}

func consumeBreakerModifier(atom *compiler.Atom, builder *action.Builder[any, any], backend action.CircuitBreakerBackend) error {
	indexes := modifierOccurrences(atom, "circuit_breaker")
	if len(indexes) == 0 {
		return nil
	}
	if len(indexes) > 1 {
		return rejectDuplicateModifier(atom, "circuit_breaker")
	}
	_, value, _ := strings.Cut(atom.Modifiers[indexes[0]], "=")
	key := strings.TrimSpace(value)
	if key == "" {
		key = atom.Name
	}
	if key == "" {
		return compiler.SourceError(atom.Pos, "modifier :circuit_breaker requires an action name when no key is supplied")
	}
	cfg := breakerConfigForAtom(atom)
	if err := builder.ApplyResilience(action.ResilienceConfig{
		CircuitBreakerBackend: &action.CircuitBreakerBackendConfig{
			Backend: backend,
			Key:     key,
			Config:  cfg,
		},
	}); err != nil {
		return compiler.SourceError(atom.Pos, "modifier :circuit_breaker: %v", err)
	}
	// Consume the modifier so the resilience bundle advisor (which runs
	// after this one) does not also install its breaker for the same atom.
	removeModifierAt(atom, indexes[0])
	return nil
}

func removeModifierAt(atom *compiler.Atom, index int) {
	atom.Modifiers = append(atom.Modifiers[:index:index], atom.Modifiers[index+1:]...)
	if index < len(atom.ModifierValues) {
		atom.ModifierValues = append(atom.ModifierValues[:index:index], atom.ModifierValues[index+1:]...)
	}
}

func parsePolicyDuration(name, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, xerr.Validation(name + " expects a positive duration, got " + strconv.Quote(value))
	}
	return d, nil
}

// breakerConfigForAtom mirrors the resilience bundle's normalized defaults
// (threshold 5, reset 30s via CircuitBreakerConfig.Normalized). Per-atom
// threshold/reset syntax parameters arrive with the B6 consolidation;
// until then the backend receives the same defaults the source runner
// uses today.
func breakerConfigForAtom(_ *compiler.Atom) action.CircuitBreakerConfig {
	return action.CircuitBreakerConfig{}.Normalized()
}
