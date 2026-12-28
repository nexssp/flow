package modifiers_core

import (
	"fmt"
	"strconv"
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
		n, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		if n <= 0 {
			return fmt.Errorf("must be positive, got %d", n)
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
		kernel(compiler.WithInheritable(compiler.WithUnique(
			compiler.Duration("timeout", (*action.Builder[any, any]).Timeout),
		))),

		kernel(compiler.WithInheritable(
			compiler.Int("retry", func(b *action.Builder[any, any], n int) *action.Builder[any, any] {
				return b.Retry(n, action.ExponentialJitter(100*time.Millisecond, 30*time.Second))
			}),
		)),

		kernel(compiler.WithInheritable(compiler.WithUnique(
			compiler.Int32("concurrency", (*action.Builder[any, any]).ConcurrencyLimit),
		))),

		kernel(compiler.WithInheritable(compiler.WithUnique(
			compiler.Duration("cache", func(b *action.Builder[any, any], ttl time.Duration) *action.Builder[any, any] {
				return b.Cache(ttl, requestkey.Default)
			}),
		))),

		kernel(compiler.WithInheritable(
			compiler.Flag("coalesce", func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Coalesce(action.NewCoalescer(), requestkey.Default)
			}),
		)),

		kernel(compiler.WithInheritable(
			compiler.Flag("dedup", func(b *action.Builder[any, any]) *action.Builder[any, any] {
				return b.Dedup(requestkey.Default)
			}),
		)),

		kernel(compiler.WithInheritable(
			compiler.Flag("idempotent", (*action.Builder[any, any]).Idempotent),
		)),

		kernel(compiler.WithInheritable(compiler.WithUnique(rateLimitModifier()))),
	}
}

// kernel marks a modifier as OwnerKernel.
func kernel(m compiler.Modifier) compiler.Modifier {
	return compiler.WithOwner(m, compiler.OwnerKernel)
}
