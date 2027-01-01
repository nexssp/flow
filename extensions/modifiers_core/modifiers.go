package modifiers_core

import (
	"fmt"
	"time"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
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
			return compiler.Flag(d.Name, (*action.Builder[any, any]).Idempotent)
		}),
		compiler.DescriptorModifier(compiler.MustModifierDescriptor("modifiers_core", "rate_limit"), func(d compiler.ModifierDescriptor) compiler.Modifier {
			modifier := rateLimitModifier()
			modifier.Name = d.Name
			return modifier
		}),
	}
}
