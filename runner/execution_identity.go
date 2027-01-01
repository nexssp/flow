package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	flowevents "github.com/nexssp/flow/extensions/events"
)

var (
	durableCountersContextKey = xctx.NewKey[*durableStepCounters]("flow.runner.durable-step-counters")
	stepIdentityContextKey    = xctx.NewKey[string]("flow.runner.step-identity")
)

// idempotentModifierName is the bare flag spelling every runner path
// matches :idempotent by (Raw never carries the parenthesized knobs).
const idempotentModifierName = "idempotent"

type durableStepCounters struct {
	mu     sync.Mutex
	counts map[string]uint64
}

func (c *durableStepCounters) next(stepName string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = make(map[string]uint64)
	}
	ordinal := c.counts[stepName]
	c.counts[stepName] = ordinal + 1
	return ordinal
}

// ensureExecutionIdentity preserves a caller-supplied Kernel execution ID or
// creates one for this invocation. The per-run occurrence counters make a
// repeated static callsite (for example, inside LoopAny) produce distinct but
// repeatable durable step names on a retry.
func ensureExecutionIdentity(ctx context.Context, cfg Config) (context.Context, string, error) {
	return ensureExecutionIdentityWithDurability(ctx, cfg.Journal != nil || cfg.IdempotencyStore != nil)
}

func ensureGeneratedExecutionIdentity(ctx context.Context, cfg GeneratedConfig) (context.Context, string, error) {
	return ensureExecutionIdentityWithDurability(ctx, cfg.Journal != nil || cfg.IdempotencyStore != nil)
}

func ensureExecutionIdentityWithDurability(ctx context.Context, durable bool) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := xctx.ExecutionIDFrom(ctx)
	if id == "" {
		id = xctx.RootExecutionIDFrom(ctx)
	}
	if id == "" {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, "", xerr.Internal("generate execution ID", err)
		}
		id = "flow-" + hex.EncodeToString(raw[:])
	}
	ctx = xctx.WithExecutionID(ctx, id)
	if xctx.IdempotencyKeyFrom(ctx) == "" {
		if requestID := xctx.RequestIDFrom(ctx); requestID != "" {
			ctx = xctx.WithIdempotencyKey(ctx, requestID)
		}
	}
	if durable {
		ctx = durableCountersContextKey.With(ctx, &durableStepCounters{})
	}
	return ctx, id, nil
}

func runnerAtomAdvisor(journal action.Journal, idempotencyStore action.IdempotencyStore) compiler.AtomAdviseFunc {
	return func(atom *compiler.Atom, builder *action.Builder[any, any]) error {
		var (
			retained        []string
			retainedValues  []compiler.ModifierValue
			retainedSources []compiler.ModifierSource
			hasIdempotent   bool
			knobs           compiler.IdempotencyKnobs
		)
		if atom.ModifierValues != nil {
			retainedValues = make([]compiler.ModifierValue, 0, len(atom.ModifierValues))
		}
		if idempotencyStore != nil {
			for i, raw := range atom.Modifiers {
				if raw == idempotentModifierName {
					hasIdempotent = true
					// Parenthesized knobs (":idempotent(ttl=24h)")
					// ride on the parallel ModifierValue; Raw stays
					// the bare flag spelling. Parse them here because
					// this advisor consumes the modifier before the
					// modifier table (and its validation) ever sees it.
					var params map[string]string
					if i < len(atom.ModifierValues) {
						params = atom.ModifierValues[i].Params
					}
					parsed, err := compiler.ParseModifierIdempotencyKnobs(params)
					if err != nil {
						return compiler.SourceError(atom.Pos, "modifier :idempotent: %v", err)
					}
					knobs = parsed
					continue
				}
				retained = append(retained, raw)
				if i < len(atom.ModifierValues) && retainedValues != nil {
					retainedValues = append(retainedValues, atom.ModifierValues[i])
				}
				if i < len(atom.ModifierSources) {
					retainedSources = append(retainedSources, atom.ModifierSources[i])
				}
			}
		} else {
			if err := validateIdempotentKnobs(atom); err != nil {
				return err
			}
		}
		secretBearing := atom.SecretBearing()
		if secretBearing && journal != nil {
			return compiler.SourceError(atom.Pos, "%s: secret-bearing actions cannot be durably journaled", atom.Name)
		}
		if secretBearing && hasIdempotent {
			return compiler.SourceError(atom.Pos, "%s: secret-bearing actions cannot use idempotency persistence", atom.Name)
		}

		if journal == nil && !hasIdempotent {
			return nil
		}
		if atom.Pos.Line <= 0 || atom.Pos.Col <= 0 {
			return compiler.SourceError(atom.Pos, "runner-managed execution needs a source-positioned action call")
		}
		staticStepName := fmt.Sprintf("%s|%s", atom.Pos.String(), atom.Name)

		if hasIdempotent {
			store := newSourceIdempotencyStore(idempotencyStore, staticStepName)
			builder.Use(action.IdempotencyMiddleware[any, any](store, action.IdempotencyConfig{
				Enabled:              true,
				Namespace:            atom.Name,
				Store:                store,
				TTL:                  knobs.TTL,
				LeaseTTL:             knobs.LeaseTTL,
				FlightTimeout:        knobs.FlightTimeout,
				MaxConcurrentFlights: knobs.MaxConcurrentFlights,
			}))
			atom.Modifiers = retained
			// ModifierValues is parallel to Modifiers: rebuild it with
			// the same index filter so retained entries keep their
			// values (typed symbols, quotes, params) aligned after the
			// :idempotent entry is stripped.
			atom.ModifierValues = retainedValues
			atom.ModifierSources = retainedSources
		}
		// The step middleware must run outside both Durable and
		// IdempotencyMiddleware so its per-occurrence identity is visible to
		// the journal and scoped idempotency store.
		builder.UseFirst(runnerStepMiddleware(journal, staticStepName))
		return nil
	}
}

// validateIdempotentKnobs validates parenthesized :idempotent knobs
// when no host store is bound. Without a store this advisor does not
// consume :idempotent, so the modifier table would normally validate
// its parameters — but the table is skipped entirely when the atom
// carries no registered modifiers (see finalizeAtomAction), so the
// check happens here to keep the no-silent-drop rule on every path.
func validateIdempotentKnobs(atom *compiler.Atom) error {
	for i, raw := range atom.Modifiers {
		if raw != idempotentModifierName {
			continue
		}
		var params map[string]string
		if i < len(atom.ModifierValues) {
			params = atom.ModifierValues[i].Params
		}
		if _, err := compiler.ParseModifierIdempotencyKnobs(params); err != nil {
			return compiler.SourceError(atom.Pos, "modifier :idempotent: %v", err)
		}
	}
	return nil
}

func runnerStepMiddleware(journal action.Journal, staticStepName string) action.Middleware[any, any] {
	return func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, req any) (any, error) {
			if flowevents.IsRouteInvocation(ctx) {
				return next(ctx, req)
			}
			ctx, counters := ensureStepCounters(ctx)
			ordinal := counters.next(staticStepName)
			stepName := fmt.Sprintf("%s#%d", staticStepName, ordinal)
			stepCtx := stepIdentityContextKey.With(ctx, stepName)
			if journal == nil {
				return next(stepCtx, req)
			}

			handler := action.Durable[any, any](journal, stepName)(next)
			return handler(stepCtx, req)
		}
	}
}
