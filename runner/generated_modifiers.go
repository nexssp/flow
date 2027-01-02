package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
	"golang.org/x/time/rate"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/secret"
	"github.com/nexssp/flow/flowruntime"
	"github.com/nexssp/flow/internal/requestkey"
)

// GeneratedModifier carries one compile-time-resolved modifier for a
// precompiled action. Values are parsed by the builder so generated code never
// needs Flow's modifier registry or parser.
type GeneratedModifier struct {
	Name         string
	StringValue  string
	StringValues []string
	// Callsite is the stable logical identity of the atom this modifier
	// was lowered from ("<pos>|<atom name>", the source runner's static
	// step name). Codegen stamps it on every modifier of an atom; only
	// :idempotent consumes it, to derive the canonical storage key.
	// Hand-built graphs may leave it empty.
	Callsite                 string
	IntValue                 int
	Int32Value               int32
	DurationNanos            int64
	RetryBackoff             string
	RetryMinBackoffNanos     int64
	RetryMaxBackoffNanos     int64
	RetryAll                 bool
	CircuitFailureThreshold  int
	CircuitResetTimeoutNanos int64
	// Idempotency knobs carry the per-action :idempotent parameters
	// (":idempotent(ttl=24h, lease=30s, flight=30s, flights=128)")
	// parsed by the builder. Zero means "kernel default", so a bare
	// :idempotent (and every hand-built graph written before these
	// fields existed) behaves exactly as before.
	IdempotencyTTLNanos             int64
	IdempotencyLeaseTTLNanos        int64
	IdempotencyFlightTimeoutNanos   int64
	IdempotencyMaxConcurrentFlights int
	// LockTTLNanos carries the optional ":exclusive(ttl=...)/
	// :leader(ttl=...)" lease TTL parsed by the builder. Zero means
	// compiler.DefaultLockTTL, so a bare flag (and every hand-built
	// graph written before this field existed) behaves as before.
	LockTTLNanos int64
}

// NewGeneratedModifierAction applies a precompiled action's Kernel modifiers
// through the same Builder methods as the source bundles.
func NewGeneratedModifierAction(target action.AnyAction, modifiers []GeneratedModifier) action.AnyAction {
	return NewGeneratedModifierActionWithRegistry(target, modifiers, action.NewCircuitBreakerRegistry())
}

// NewGeneratedModifierActionWithRegistry applies modifiers while sharing breaker state
// only with actions in the same generated program graph.
//
// Host policy backends (PolicyServices) are resolved from the execution
// context at Do time, not at build time: the graph is built once at
// init, so :rate_limit, :cache, :circuit_breaker, :exclusive, :leader
// and :transactional consult the
// services bound by ExecuteGeneratedProgram on every call and fall back
// to today's process-local behavior when none are bound. Modifier
// application order is preserved; the context-resolved middleware is
// installed outermost-first in modifier order by wrapping the built
// action per modifier (see applyGeneratedRateLimit, applyGeneratedCache
// applyGeneratedBreaker, applyGeneratedLock and
// applyGeneratedTransactional below). :transactional has no local
// fallback: without a bound TxRunner it fails at execution time with
// a descriptive error instead of silently running outside a
// transaction (the source path rejects the same program at compile
// time).
//
//nolint:gocyclo // Flat dispatch over the supported Kernel modifier vocabulary.
func NewGeneratedModifierActionWithRegistry(target action.AnyAction, modifiers []GeneratedModifier, breakers *action.CircuitBreakerRegistry) action.AnyAction {
	if target == nil {
		return generatedModifierErrorAction("generated modifier target is nil")
	}
	if len(modifiers) == 0 {
		return target
	}
	if breakers == nil {
		return generatedModifierErrorAction("generated circuit-breaker registry is nil")
	}
	builder := action.Dynamic(target)
	// :as=name payload merge (F1a) is applied after the loop so the
	// merge is outermost — once, on the final success — regardless of
	// where :as= is written among the step's modifiers, mirroring the
	// source path's UseFirst registration. Unique:true in the
	// descriptor table guarantees at most one :as= per atom.
	asMergeName := ""
	for i := range modifiers {
		modifier := &modifiers[i]
		if err := validateGeneratedModifierValue(modifier); err != nil {
			return generatedModifierErrorAction(err.Error())
		}
		switch modifier.Name {
		case "timeout":
			builder = builder.Timeout(time.Duration(modifier.DurationNanos))
		case "retry":
			backoff := generatedRetryBackoff(modifier)
			if modifier.RetryAll {
				builder = builder.RetryIf(modifier.IntValue, backoff, action.AlwaysRetryPredicate)
			} else {
				builder = builder.Retry(modifier.IntValue, backoff)
			}
		case "concurrency":
			builder = builder.ConcurrencyLimit(modifier.Int32Value)
		case "circuit_breaker":
			key := strings.TrimSpace(modifier.StringValue)
			if key == "" {
				meta := builder.Describe()
				if meta == nil || strings.TrimSpace(meta.Name) == "" {
					return generatedModifierErrorAction("generated :circuit_breaker requires an action name when no key is supplied")
				}
				key = strings.TrimSpace(meta.Name)
			}
			config := action.CircuitBreakerConfig{
				FailureThreshold: modifier.CircuitFailureThreshold,
				ResetTimeout:     time.Duration(modifier.CircuitResetTimeoutNanos),
			}.Normalized()
			var applyErr error
			builder, applyErr = applyGeneratedBreaker(builder, breakers, key, config)
			if applyErr != nil {
				return generatedModifierErrorAction(fmt.Sprintf("generated :circuit_breaker %q: %v", key, applyErr))
			}
		case "cache":
			builder = applyGeneratedCache(builder, time.Duration(modifier.DurationNanos))
		case "coalesce":
			builder = builder.Coalesce(action.NewCoalescer(), requestkey.Default)
		case "dedup":
			builder = builder.Dedup(requestkey.Default)
		case idempotentModifierName:
			// Parity with the source runner (runnerAtomAdvisor): a
			// secret-bearing action must never persist through the
			// idempotency store. Precompiled codegen already refuses to
			// emit secret-bearing atoms, so builder-produced graphs
			// cannot reach this; hand-built graphs bypass codegen, and
			// kernel exposes no request/response types on action meta
			// to check statically. The guard therefore inspects the
			// runtime request/response values instead: it runs inside
			// the idempotency boundary (UseOnExecution), so a replay
			// never re-checks, and it fails before the handler runs and
			// before anything is stored when either value carries a
			// secret.Value.
			//
			// When codegen recorded the atom's callsite, install the
			// shared step-identity middleware outermost so the merged
			// store derives the same canonical key as the source runner
			// for the same .nflow source (A1). Hand-built graphs without
			// a callsite keep the store-identity-only derivation.
			if callsite := strings.TrimSpace(modifier.Callsite); callsite != "" {
				builder = builder.UseFirst(generatedStepIdentityMiddleware(callsite))
			}
			builder = builder.UseOnExecution(generatedSecretBearingGuard(builder))
			// Per-action knobs compose with the step-scoped store via
			// IdempotentWithConfig; with all-zero knobs this is exactly
			// the previous IdempotentWithStore behavior (kernel
			// defaults). The knobs change only TTL/lease/flight
			// tuning — never key derivation or the secret guard
			// installed above.
			builder = builder.IdempotentWithConfig(action.IdempotencyConfig{
				Enabled:              true,
				Store:                newGeneratedIdempotencyStore(strings.TrimSpace(modifier.Callsite)),
				TTL:                  time.Duration(modifier.IdempotencyTTLNanos),
				LeaseTTL:             time.Duration(modifier.IdempotencyLeaseTTLNanos),
				FlightTimeout:        time.Duration(modifier.IdempotencyFlightTimeoutNanos),
				MaxConcurrentFlights: modifier.IdempotencyMaxConcurrentFlights,
			})
		case "rate_limit":
			builder = applyGeneratedRateLimit(builder, modifier.IntValue)
		case "name":
			builder = builder.Name(modifier.StringValue)
		case "desc", "description":
			builder = builder.Description(modifier.StringValue)
		case "example":
			var example any
			if err := json.Unmarshal([]byte(modifier.StringValue), &example); err != nil {
				return generatedModifierErrorAction(fmt.Sprintf("generated modifier :example: %v", err))
			}
			builder = builder.Example(example)
		case "status":
			builder = builder.SuccessStatus(modifier.IntValue)
		case "tag":
			builder = builder.Tag(modifier.StringValues...)
		case "scope":
			switch strings.ToLower(modifier.StringValue) {
			case "public":
				builder = builder.Public()
			case "internal":
				builder = builder.Internal()
			case "system":
				builder = builder.System()
			default:
				return generatedModifierErrorAction(fmt.Sprintf("generated modifier :scope: invalid scope %q", modifier.StringValue))
			}
		case "read_only":
			builder = builder.Tag("read_only")
		case "audit":
			builder = builder.Tag("audit")
		case "debug":
			builder = builder.Tag("debug")
		case "deprecated":
			builder = builder.Tag("deprecated")
		case "strict", "lenient":
			// :strict is recognized by compiler strict-mode configuration;
			// :lenient suppresses it. Neither changes an action's metadata.
		case "auth":
			builder = builder.RequireAuth()
		case "role":
			for _, role := range modifier.StringValues {
				builder = builder.RequireRole(role)
			}
		case "perm":
			for _, permission := range modifier.StringValues {
				builder = builder.RequirePermission(permission)
			}
		case "feature":
			for _, feature := range modifier.StringValues {
				builder = builder.RequireFeature(feature)
			}
		case "tenant":
			builder = builder.RequireTenant()
		case "role-any":
			builder = builder.RequireAnyRole(modifier.StringValues...)
		case "feature-any":
			builder = builder.RequireAnyFeature(modifier.StringValues...)
		case "once":
			builder = builder.Once()
		case "hedge":
			builder = applyGeneratedHedge(builder, time.Duration(modifier.DurationNanos))
		case compiler.ModifierExclusive, compiler.ModifierLeader:
			builder = applyGeneratedLock(builder, modifier.Name, time.Duration(modifier.LockTTLNanos))
		case "transactional":
			builder = builder.Transactional(&generatedTxRunner{})
		case "compensate":
			// :compensate is saga syntax, not an action modifier: the
			// saga keyword primary consumes it (with its following
			// action expression) before modifier application. Reaching
			// here means it was written outside a saga block, or in a
			// hand-built generated graph — reject loudly instead of
			// silently dropping the compensation.
			return generatedModifierErrorAction("generated modifier :compensate is only valid inside a saga { ... } block (as :compensate <action>); it cannot be applied to a standalone action")
		case "as":
			asMergeName = modifier.StringValue
		default:
			return generatedModifierErrorAction(fmt.Sprintf("generated modifier :%s is not supported", modifier.Name))
		}
	}
	if asMergeName != "" {
		// Build the merge wrapper once, at build time, around the fully
		// built inner chain: per-request construction would rebuild the
		// action (and lose its identity/metadata) on every call.
		// NewAsMerge wraps via action.Dynamic(inner), preserving the
		// inner action's identity.
		return flowruntime.NewAsMerge(asMergeName, builder.Build())
	}
	return builder.Build()
}

// validateGeneratedModifierValue enforces the descriptor value rules
// on already-parsed generated values, so a hand-built GeneratedModifier
// (the direct Go API) is rejected exactly like the source and
// codegen paths reject the equivalent DSL text. Unknown names fall
// through to the switch's "not supported" error action.
//
// Name-specific positivity rules run first; kind-level rules (flag
// takes no value, list needs at least one value, example must be
// valid JSON) are derived from the descriptor's Kind, so a new
// flag/list/JSON descriptor is validated here automatically.
func validateGeneratedModifierValue(modifier *GeneratedModifier) error {
	switch modifier.Name {
	case "timeout", "cache", "hedge":
		if modifier.DurationNanos <= 0 {
			return fmt.Errorf("generated modifier :%s expects a positive duration, got %s", modifier.Name, time.Duration(modifier.DurationNanos))
		}
	case "retry":
		if modifier.IntValue < 0 {
			return fmt.Errorf("generated modifier :retry expects a non-negative retry count (0 or greater), got %d", modifier.IntValue)
		}
	case "concurrency":
		if modifier.Int32Value <= 0 {
			return fmt.Errorf("generated modifier :concurrency expects a positive limit, got %d", modifier.Int32Value)
		}
	case "rate_limit":
		if modifier.IntValue <= 0 {
			return fmt.Errorf("generated modifier :rate_limit must be positive, got %d", modifier.IntValue)
		}
	case "scope":
		switch strings.ToLower(modifier.StringValue) {
		case "public", "internal", "system":
		default:
			return fmt.Errorf("generated modifier :scope: invalid scope %q (want public, internal, or system)", modifier.StringValue)
		}
	case "as":
		if err := flowruntime.ValidateExpressionBindingName(modifier.StringValue); err != nil {
			return fmt.Errorf("generated modifier :as=: %w", err)
		}
	case compiler.ModifierExclusive, compiler.ModifierLeader:
		if modifier.LockTTLNanos < 0 {
			return fmt.Errorf("generated modifier :%s expects a non-negative lock ttl, got %s", modifier.Name, time.Duration(modifier.LockTTLNanos))
		}
	case idempotentModifierName:
		if err := validateGeneratedIdempotencyKnobs(modifier); err != nil {
			return err
		}
	}
	descriptor, ok := compiler.ModifierDescriptorByName(modifier.Name)
	if !ok {
		return nil
	}
	return validateGeneratedModifierKind(modifier, descriptor)
}

// validateGeneratedModifierKind enforces the kind-level rules derived
// from the descriptor: a flag takes no value, a list needs at least one
// value, and an example must be valid JSON. Other kinds carry
// name-specific rules handled by validateGeneratedModifierValue.
func validateGeneratedModifierKind(modifier *GeneratedModifier, descriptor compiler.ModifierDescriptor) error {
	switch descriptor.Kind {
	case compiler.ModifierKindFlag:
		if modifier.StringValue != "" {
			return fmt.Errorf("generated modifier :%s flag does not take a value, got %q", modifier.Name, modifier.StringValue)
		}
	case compiler.ModifierKindStringList:
		if len(modifier.StringValues) == 0 {
			return fmt.Errorf("generated modifier :%s expected at least one value", modifier.Name)
		}
	case compiler.ModifierKindJSON:
		var parsed any
		if err := json.Unmarshal([]byte(modifier.StringValue), &parsed); err != nil {
			return fmt.Errorf("generated modifier :example: decode JSON: %w", err)
		}
	case compiler.ModifierKindAny, compiler.ModifierKindString, compiler.ModifierKindInt,
		compiler.ModifierKindInt32, compiler.ModifierKindInt64, compiler.ModifierKindFloat64,
		compiler.ModifierKindDuration:
		// Kinds whose value rules are name-specific (handled above)
		// or carry no kind-level constraint.
	}
	return nil
}

// validateGeneratedIdempotencyKnobs rejects negative hand-set knobs.
// Knobs are already parsed (builder) or hand-set (direct Go API); zero
// means kernel default and is always valid. A negative value can only
// come from a hand-built graph, so reject it here with the same message
// shape as the other generated validations instead of letting the
// kernel store setup misbehave at runtime.
func validateGeneratedIdempotencyKnobs(modifier *GeneratedModifier) error {
	if modifier.IdempotencyTTLNanos < 0 {
		return fmt.Errorf("generated modifier :idempotent ttl expects a positive duration, got %s", time.Duration(modifier.IdempotencyTTLNanos))
	}
	if modifier.IdempotencyLeaseTTLNanos < 0 {
		return fmt.Errorf("generated modifier :idempotent lease expects a positive duration, got %s", time.Duration(modifier.IdempotencyLeaseTTLNanos))
	}
	if modifier.IdempotencyFlightTimeoutNanos < 0 {
		return fmt.Errorf("generated modifier :idempotent flight expects a positive duration, got %s", time.Duration(modifier.IdempotencyFlightTimeoutNanos))
	}
	if modifier.IdempotencyMaxConcurrentFlights < 0 {
		return fmt.Errorf("generated modifier :idempotent flights expects a positive count, got %d", modifier.IdempotencyMaxConcurrentFlights)
	}
	return nil
}

func generatedRetryBackoff(modifier *GeneratedModifier) func(attempt int) time.Duration {
	if modifier.RetryBackoff == "" {
		return action.ExponentialJitter(compiler.DefaultRetryMinBackoff, compiler.DefaultRetryMaxBackoff)
	}
	minimum := time.Duration(modifier.RetryMinBackoffNanos)
	maximum := time.Duration(modifier.RetryMaxBackoffNanos)
	switch modifier.RetryBackoff {
	case "constant":
		return action.ConstantBackoff(minimum)
	case "exponential":
		return action.ExponentialBackoff(minimum, maximum)
	default:
		return action.ExponentialJitter(minimum, maximum)
	}
}

func generatedModifierErrorAction(message string) action.AnyAction {
	return action.New("generated.modifier", func(context.Context, any) (any, error) {
		return nil, fmt.Errorf("%s", message)
	}).Build()
}

// generatedSecretBearingGuard rejects a generated :idempotent call whose
// runtime request or response contains a secret.Value. It is the
// generated-path counterpart of the source runner's compile-time ban
// (compiler.Atom.SecretBearing): builder-produced graphs cannot contain
// secret-bearing atoms at all, so this only fires for hand-built graphs
// via the direct Go API. The guard is installed unconditionally with
// :idempotent — even when no host store is bound, the delegating store
// still persists to its process-local fallback, so the ban must apply
// there too (unlike the source advisor, which only consumes
// :idempotent when a host store is configured). The rejection is an
// xerr.Validation (permanent class): it carries structured
// classification for downstream status mapping and is never retried by
// kernel's default retry predicate, even alongside :retry. The error
// names the action as currently described by the builder (so an
// earlier :name modifier is honored, matching applyGeneratedRateLimit)
// and never echoes request or response content.
func generatedSecretBearingGuard(builder *action.Builder[any, any]) action.Middleware[any, any] {
	name := "generated action"
	if meta := builder.Describe(); meta != nil && strings.TrimSpace(meta.Name) != "" {
		name = meta.Name
	}
	rejection := func() error {
		return xerr.Validation(name + ": secret-bearing actions cannot use idempotency persistence")
	}
	return func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, req any) (any, error) {
			if secret.Contains(req) {
				return nil, rejection()
			}
			res, err := next(ctx, req)
			if err != nil {
				return res, err
			}
			if secret.Contains(res) {
				return nil, rejection()
			}
			return res, nil
		}
	}
}

// --- Context-resolved host policy backends (Step 1: PolicyServices) ---
//
// Generated graphs are built once at init, before any execution context
// exists, so host backends cannot be bound at build time. Like the
// delegating idempotency store, each policy below resolves its backend
// from the context on every call and falls back to today's process-local
// behavior when the host configured none. Modifier application order is
// preserved because each helper wraps the builder at its switch position.

// applyGeneratedRateLimit installs :rate_limit. With a host limiter the
// declared n is ignored (the limiter owns admission) and the key is the
// action name, mirroring the source advisor. Without one, the local
// token bucket with burst = n applies exactly as before.
func applyGeneratedRateLimit(builder *action.Builder[any, any], n int) *action.Builder[any, any] {
	actionName := ""
	if meta := builder.Describe(); meta != nil {
		actionName = meta.Name
	}
	return builder.RateLimitDistributed(&generatedRateLimiter{localRPS: float64(n), localBurst: n, actionName: actionName}, nil)
}

type generatedRateLimiter struct {
	localRPS   float64
	localBurst int
	actionName string
	bucket     *generatedTokenBucket
	once       sync.Once
}

func (l *generatedRateLimiter) Allow(ctx context.Context, _ string) (bool, error) {
	if services := generatedPolicyServicesFromContext(ctx); services.RateLimiter != nil {
		return services.RateLimiter.Allow(ctx, l.actionName)
	}
	l.once.Do(func() { l.bucket = newGeneratedTokenBucket(l.localRPS, l.localBurst) })
	if !l.bucket.Allow() {
		return false, nil
	}
	return true, nil
}

// generatedTokenBucket adapts golang.org/x/time/rate — the same limiter
// kernel's local RateLimit uses — to the small Allow() shape the
// delegating limiter needs.
type generatedTokenBucket struct {
	limiter *rate.Limiter
}

func newGeneratedTokenBucket(rps float64, burst int) *generatedTokenBucket {
	if burst < 1 {
		burst = 1
	}
	return &generatedTokenBucket{limiter: rate.NewLimiter(rate.Limit(rps), burst)}
}

func (b *generatedTokenBucket) Allow() bool { return b.limiter.Allow() }

// applyGeneratedHedge installs :hedge at its declared position.
// Mirroring the source path's hedgedExecution in modifiers_core,
// the hedge middleware wraps the downstream chain (next: later
// modifiers plus the handler) in a built action and hedges that
// with the kernel's action.Hedge. Earlier modifiers stay on the
// builder outside the hedge and run exactly once per attempt —
// wrapping builder.Build() instead would bake them into the
// hedged copy AND keep them on the outer builder, double-applying
// them (:exclusive self-conflicts, :rate_limit double-consumes,
// :retry multiplies) while silently bypassing everything in next.
// The outer builder is never replaced, so its metadata (name,
// description, tags, scope) survives intact — action.Hedge alone
// would return a fresh Builder carrying only the wrapper name.
func applyGeneratedHedge(builder *action.Builder[any, any], delay time.Duration) *action.Builder[any, any] {
	name := ""
	if meta := builder.Describe(); meta != nil {
		name = meta.Name
	}
	return builder.UseOnExecution(func(next action.Fn[any, any]) action.Fn[any, any] {
		hedged := action.Hedge(name, action.New(name, next).Build(), delay).Build()
		return func(ctx context.Context, req any) (any, error) {
			return hedged.Do(ctx, req)
		}
	})
}

// applyGeneratedLock installs :exclusive/:leader as execution
// middleware that resolves the backend from the context per call,
// mirroring the source advisor's preference order: the host
// FencedMutex first (ownership-checked leases via the kernel's
// ExclusiveFenced/LeaderOnlyFenced), then the host Mutex (plain
// Exclusive/LeaderOnly), then the graph's kernel memory fenced
// mutex — the generated counterpart of the source fallback, and
// never a silent no-op. Resolving per call (instead of delegating
// through one fenced adapter) keeps the plain-Mutex host on honest
// plain-lock semantics: a Mutex cannot renew fenced leases, so it
// must not be dressed up as a FencedMutex. The exclusive key is
// the action name (Flow requests are any/any, so per-action
// exclusivity is the meaning); :leader uses the kernel's constant
// leader key. A zero ttl means compiler.DefaultLockTTL, resolved
// here so hand-built graphs and codegen agree. The per-call
// ephemeral builder allocation is confined to lock-carrying
// actions, which are coordination points by definition.
func applyGeneratedLock(builder *action.Builder[any, any], name string, ttl time.Duration) *action.Builder[any, any] {
	if ttl <= 0 {
		ttl = compiler.DefaultLockTTL
	}
	actionName := ""
	if meta := builder.Describe(); meta != nil {
		actionName = meta.Name
	}
	memory := action.NewMemoryFencedMutex()
	return builder.UseOnExecution(func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, req any) (any, error) {
			services := generatedPolicyServicesFromContext(ctx)
			ephemeral := action.New(actionName, next)
			switch {
			case services.FencedMutex != nil:
				if name == compiler.ModifierExclusive {
					ephemeral.ExclusiveFenced(services.FencedMutex, ttl, func(any) string { return actionName })
				} else {
					ephemeral.LeaderOnlyFenced(services.FencedMutex, ttl)
				}
			case services.Mutex != nil:
				if name == compiler.ModifierExclusive {
					ephemeral.Exclusive(services.Mutex, ttl, func(any) string { return actionName })
				} else {
					ephemeral.LeaderOnly(services.Mutex, ttl)
				}
			default:
				if name == compiler.ModifierExclusive {
					ephemeral.ExclusiveFenced(memory, ttl, func(any) string { return actionName })
				} else {
					ephemeral.LeaderOnlyFenced(memory, ttl)
				}
			}
			return ephemeral.Build().Do(ctx, req)
		}
	})
}

// generatedTxRunner resolves the host TxRunner from the execution
// context per call. Unlike the locks there is no process-local
// transaction, so an unbound TxRunner is a descriptive execution
// error — never the kernel's nil-runner pass-through.
type generatedTxRunner struct{}

func (generatedTxRunner) RunInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	services := generatedPolicyServicesFromContext(ctx)
	if services.TxRunner == nil {
		// Permanent configuration error, not a transient outage:
		// xerr.Validation is classified permanent, so a surrounding
		// :retry does not waste backoff retries on it.
		return xerr.Validation("generated :transactional requires a host TxRunner (PolicyServices.TxRunner): bind it via GeneratedConfig.PolicyServices.TxRunner or remove the modifier")
	}
	return services.TxRunner.RunInTx(ctx, fn)
}

// applyGeneratedCache installs :cache via one delegating layer. When the
// execution context carries host layers, only those layers are used:
// the graph-shared local layer must never serve one host's values to
// another host, nor resurrect keys another replica invalidated. With no
// host layers the local memory layer applies unchanged, exactly as
// before PolicyServices existed. Hosts that want L1+L2 put their own
// per-host memory layer first in CacheLayers.
func applyGeneratedCache(builder *action.Builder[any, any], ttl time.Duration) *action.Builder[any, any] {
	return builder.Cache(ttl, requestkey.Default, &generatedCacheLayer{})
}

type generatedCacheLayer struct {
	inner *generatedMemoryCacheLayer
	once  sync.Once
}

// generatedMemoryCacheLayer is a bounded TTL map layer used when no host
// layers are configured. It mirrors kernel's default memory KV
// (capacity 65536, expired entries evicted on overflow, expiry
// re-checked under the write lock before deletion) because kernel's
// default KV type is unexported.
const generatedCacheCapacity = 65536

type generatedMemoryCacheLayer struct {
	mu sync.RWMutex
	m  map[string]generatedCacheEntry
}

type generatedCacheEntry struct {
	val     any
	expires time.Time
}

func newGeneratedMemoryCacheLayer() *generatedMemoryCacheLayer {
	return &generatedMemoryCacheLayer{m: make(map[string]generatedCacheEntry)}
}

func (l *generatedMemoryCacheLayer) Get(_ context.Context, key string) (val any, hit bool, err error) {
	l.mu.RLock()
	entry, ok := l.m[key]
	l.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	if !entry.expires.IsZero() && time.Now().After(entry.expires) {
		l.mu.Lock()
		// Re-check under the write lock: a concurrent Set may have
		// replaced the expired entry. Delete only if the current entry
		// is itself expired, so a fresh value written in the meantime
		// (even on the same clock tick) is never removed.
		if current, exists := l.m[key]; exists && !current.expires.IsZero() && time.Now().After(current.expires) {
			delete(l.m, key)
		}
		l.mu.Unlock()
		return nil, false, nil
	}
	return entry.val, true, nil
}

func (l *generatedMemoryCacheLayer) Set(_ context.Context, key string, val any, ttl time.Duration) error {
	var expires time.Time
	if ttl > 0 {
		expires = time.Now().Add(ttl)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.m[key]; !exists && len(l.m) >= generatedCacheCapacity {
		now := time.Now()
		for k, entry := range l.m {
			if !entry.expires.IsZero() && now.After(entry.expires) {
				delete(l.m, k)
			}
		}
		for k := range l.m {
			if len(l.m) < generatedCacheCapacity {
				break
			}
			delete(l.m, k)
		}
	}
	l.m[key] = generatedCacheEntry{val: val, expires: expires}
	return nil
}

// Get implements action.CacheLayer[any]. With host layers configured it
// reads only from them; without, it reads the local memory layer.
func (l *generatedCacheLayer) Get(ctx context.Context, key string) (val any, hit bool, err error) {
	if host := generatedPolicyServicesFromContext(ctx).hostCacheLayers(); len(host) > 0 {
		for _, layer := range host {
			val, hit, err := layer.Get(ctx, key)
			if err != nil || hit {
				return val, hit, err
			}
		}
		return nil, false, nil
	}
	l.once.Do(func() { l.inner = newGeneratedMemoryCacheLayer() })
	return l.inner.Get(ctx, key)
}

// Set implements action.CacheLayer[any]. With host layers configured it
// writes only to them; without, it writes the local memory layer.
func (l *generatedCacheLayer) Set(ctx context.Context, key string, val any, ttl time.Duration) error {
	if host := generatedPolicyServicesFromContext(ctx).hostCacheLayers(); len(host) > 0 {
		for _, layer := range host {
			if err := layer.Set(ctx, key, val, ttl); err != nil {
				return err
			}
		}
		return nil
	}
	l.once.Do(func() { l.inner = newGeneratedMemoryCacheLayer() })
	return l.inner.Set(ctx, key, val, ttl)
}

// applyGeneratedBreaker installs :circuit_breaker. Resolution per call:
// host backend wins, then a host-configured registry from context, then
// the graph's init-time registry (today's behavior).
func applyGeneratedBreaker(builder *action.Builder[any, any], breakers *action.CircuitBreakerRegistry, key string, config action.CircuitBreakerConfig) (*action.Builder[any, any], error) {
	delegate := &generatedBreakerBackend{fallback: breakers, key: key, config: config}
	if err := builder.ApplyResilience(action.ResilienceConfig{
		CircuitBreakerBackend: &action.CircuitBreakerBackendConfig{Backend: delegate, Key: key, Config: config},
	}); err != nil {
		return builder, err
	}
	return builder, nil
}

type generatedBreakerBackend struct {
	fallback *action.CircuitBreakerRegistry
	key      string
	config   action.CircuitBreakerConfig
}

func (b *generatedBreakerBackend) Acquire(ctx context.Context, key string, config action.CircuitBreakerConfig) (action.CircuitBreakerPermit, bool, error) {
	services := generatedPolicyServicesFromContext(ctx)
	if services.CircuitBreakerBackend != nil {
		return services.CircuitBreakerBackend.Acquire(ctx, b.key, b.config)
	}
	registry := b.fallback
	if configured, ok := generatedBreakerRegistryKey.From(ctx); ok && configured != nil {
		registry = configured
	}
	return registry.Acquire(ctx, key, config)
}

func (b *generatedBreakerBackend) Complete(ctx context.Context, key string, permit action.CircuitBreakerPermit, outcome action.CircuitBreakerOutcome) error {
	services := generatedPolicyServicesFromContext(ctx)
	if services.CircuitBreakerBackend != nil {
		return services.CircuitBreakerBackend.Complete(ctx, b.key, permit, outcome)
	}
	registry := b.fallback
	if configured, ok := generatedBreakerRegistryKey.From(ctx); ok && configured != nil {
		registry = configured
	}
	return registry.Complete(ctx, key, permit, outcome)
}
