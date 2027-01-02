package modifiers_core

import (
	"context"
	"fmt"
	"time"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/flowruntime"
	"github.com/nexssp/flow/internal/requestkey"
)

func rateLimitModifier() compiler.Modifier {
	modifier := compiler.Int("rate_limit", func(b *action.Builder[any, any], n int) *action.Builder[any, any] {
		return b.RateLimit(float64(n), n)
	})
	apply := modifier.Apply
	modifier.Apply = func(b *action.Builder[any, any], raw string) error {
		if _, err := compiler.ParseModifierRateLimit(raw); err != nil {
			return err
		}
		return apply(b, raw)
	}
	applyNative := modifier.ApplyNative
	modifier.ApplyNative = func(b *action.Builder[any, any], value any) error {
		n, ok := value.(int)
		if !ok {
			return fmt.Errorf("expected int typed value, got %T", value)
		}
		if n <= 0 {
			return fmt.Errorf("must be positive, got %d", n)
		}
		return applyNative(b, value)
	}
	return modifier
}

// Modifiers returns the Kernel-owned policy modifiers. Every entry is
// tagged OwnerKernel so NewModifierTable permits registration only from
// this bundle.
func Modifiers() []compiler.Modifier {
	return []compiler.Modifier{
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "timeout"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Duration(d.Name, (*action.Builder[any, any]).Timeout)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "retry"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Int(d.Name, func(b *action.Builder[any, any], n int) *action.Builder[any, any] {
				// Intentional alignment (Step 2 / D2): this table fallback
				// previously hardcoded ExponentialJitter(100ms, 30s), drifting
				// from the retry bundle and the generated runner, which both
				// default to (10ms, 2s). One default window now applies on
				// every path unless the host configures @require options.
				return b.Retry(n, action.ExponentialJitter(compiler.DefaultRetryMinBackoff, compiler.DefaultRetryMaxBackoff))
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "concurrency"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Int32(d.Name, (*action.Builder[any, any]).ConcurrencyLimit)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "cache"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Duration(d.Name, func(b *action.Builder[any, any], ttl time.Duration) *action.Builder[any, any] {
				return b.Cache(ttl, requestkey.Default)
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "coalesce"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Coalesce(action.NewCoalescer(), requestkey.Default)
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "dedup"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Dedup(requestkey.Default)
			})
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "idempotent"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			// :idempotent is a flag with optional parenthesized knobs
			// (":idempotent(ttl=24h, lease=30s)"). ApplyWithParams
			// parses them through the SSOT descriptor parser; with no
			// parameters the zero knobs reproduce the previous
			// Idempotent() behavior exactly (kernel defaults, own
			// process-local store). When the runner configured a host
			// idempotency store, runnerAtomAdvisor consumes the
			// modifier before this table runs and forwards the same
			// knobs into its host-store-backed configuration.
			return compiler.Modifier{
				Name:      d.Name,
				ValueKind: compiler.ModifierKindFlag,
				// Apply serves direct callers that invoke the
				// registered callback without a modifier table (the
				// bare flag, kernel defaults); ApplyAllValues prefers
				// ApplyWithParams whenever it is set, so the table
				// path always forwards any parenthesized knobs.
				Apply: func(b *action.Builder[any, any], _ string) error {
					b.IdempotentWithConfig(action.IdempotencyConfig{Enabled: true})
					return nil
				},
				ApplyWithParams: func(b *action.Builder[any, any], _ string, params map[string]string) error {
					knobs, err := compiler.ParseModifierIdempotencyKnobs(params)
					if err != nil {
						return err
					}
					b.IdempotentWithConfig(action.IdempotencyConfig{
						Enabled:              true,
						TTL:                  knobs.TTL,
						LeaseTTL:             knobs.LeaseTTL,
						FlightTimeout:        knobs.FlightTimeout,
						MaxConcurrentFlights: knobs.MaxConcurrentFlights,
					})
					return nil
				},
			}
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "rate_limit"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			modifier := rateLimitModifier()
			modifier.Name = d.Name
			return modifier
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "once"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Flag(d.Name, (*action.Builder[any, any]).Once)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "hedge"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			return compiler.Duration(d.Name, func(b *action.Builder[any, any], delay time.Duration) *action.Builder[any, any] {
				return b.UseOnExecution(hedgedExecution(b, delay))
			})
		}),
		// :as=name merges the step result into the payload (F1a). The
		// merge wrapper is installed outermost (UseFirst prepends at
		// index 0 and Build composes backward, so index 0 runs first and
		// finishes last) — regardless of where :as= is declared among the
		// step's modifiers it wraps everything else: :retry retries
		// inside the merge (merged once, on final success) and :cache
		// caches the inner result only, never a merged payload that
		// would leak one caller's keys into another's. The compile-time
		// checks (map payload, never-both, duplicates) live in typed
		// analysis. Names are validated through the binding-name SSOT so
		// direct table callers reject exactly what compiled programs do.
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "as"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			modifier := compiler.String(d.Name, func(b *action.Builder[any, any], name string) *action.Builder[any, any] {
				return b.UseFirst(asMergeMiddleware(name))
			})
			apply := modifier.Apply
			modifier.Apply = func(b *action.Builder[any, any], raw string) error {
				if err := flowruntime.ValidateExpressionBindingName(raw); err != nil {
					return fmt.Errorf("modifier :as=: %w", err)
				}
				return apply(b, raw)
			}
			return modifier
		}),
	}
}

// asMergeMiddleware adapts flowruntime.NewAsMerge (an action wrapper)
// to a builder middleware: the merge sees the request before the inner
// chain and the final output after it.
func asMergeMiddleware(name string) action.Middleware[any, any] {
	return func(next action.Fn[any, any]) action.Fn[any, any] {
		inner := action.New("as-merge:"+name, next).Build()
		merged := flowruntime.NewAsMerge(name, inner)
		return func(ctx context.Context, req any) (any, error) {
			return merged.DoAny(ctx, req)
		}
	}
}

// hedgedExecution adapts the kernel's action.Hedge to a builder-stage
// modifier: Hedge needs a *BuiltAction, so the middleware wraps the
// next stage of the chain (everything declared after :hedge plus the
// handler) in a built action and hedges that, at its declared
// position in the modifier order — exactly what the generated runner
// does. The hedge name comes from the builder metadata, the same
// name kernel Hedge stamps on its wrapper action.
func hedgedExecution(b *action.Builder[any, any], delay time.Duration) action.Middleware[any, any] {
	name := ""
	if meta := b.Describe(); meta != nil {
		name = meta.Name
	}
	return func(next action.Fn[any, any]) action.Fn[any, any] {
		hedged := action.Hedge(name, action.New(name, next).Build(), delay).Build()
		return func(ctx context.Context, req any) (any, error) {
			return hedged.Do(ctx, req)
		}
	}
}
