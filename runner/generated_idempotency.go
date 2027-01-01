package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"path/filepath"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
)

// generatedIdempotencyStoreKey carries the store configured for the current
// ExecuteGeneratedProgram call. The generated action graph is built once at
// init, before any execution context exists, so the store cannot be bound at
// build time; it is resolved from the context on every store call instead.
var generatedIdempotencyStoreKey = xctx.NewKey[action.IdempotencyStore]("flow.runner.generated-idempotency-store")

// generatedIdempotencyScopeKey records how the idempotency token in ctx was
// scoped for the store currently in effect: the bare caller token plus the
// store identity that produced it. It lives in an immutable context value
// (not the mutable RequestScope), so nested executions can detect and undo
// an outer scoping without mutating the caller's token.
var generatedIdempotencyScopeKey = xctx.NewKey[generatedIdempotencyScope]("flow.runner.generated-idempotency-scope")

type generatedIdempotencyScope struct {
	storeID     string
	bareKey     string
	scopedToken string
	hasScope    bool
}

// The delegating store itself — claim state machine and canonical storage
// keys — lives in idempotency_store.go (scopedIdempotencyStore), shared
// with the source runner. This file keeps only the context plumbing unique
// to precompiled execution: resolving the per-execution store and scoping
// the caller's token so kernel's shared flights stay store-isolated.
//
// Store isolation: kernel's shared flights are keyed by
// scopedIdempotencyKey(namespace, scopeHash, token) before the store is
// consulted, so store-level key rewriting cannot isolate flights across
// different configured stores. ExecuteGeneratedProgram therefore scopes the
// context idempotency token by resolved-store identity before the action
// runs (see generatedStoreScopedToken), which makes flight keys
// store-scoped. Storage keys are derived separately by the canonical key
// function from the bare token, so source and precompiled runs against one
// store converge on the same storage key (Step 4, A1) while flights stay
// isolated per store. Direct DoAny calls that bypass
// ExecuteGeneratedProgram keep kernel's default flight sharing; the
// generated-program entry point is the production path.

// generatedStoreIdentity returns a stable identity for the resolved store,
// used to scope the caller's idempotency token per store. FileJournal
// identity is its canonical root directory, stable across restarts and
// across relative/absolute spellings of the same directory; other stores
// use pointer identity, stable for the process lifetime. A nil store (the
// fallback path) gets a fixed identity.
func generatedStoreIdentity(store action.IdempotencyStore) string {
	if store == nil {
		return "genfb"
	}
	if journal, ok := store.(*FileJournal); ok && journal.root != nil {
		// NewFileJournal already absolutizes the directory before
		// OpenRoot; Abs here keeps the identity stable even if that
		// ever changes, and EvalSymlinks folds symlink spellings of
		// the same directory into one identity.
		name := journal.root.Name()
		if abs, err := filepath.Abs(name); err == nil {
			name = abs
		}
		if canonical, err := filepath.EvalSymlinks(name); err == nil {
			name = canonical
		}
		return "genf" + shortStoreHash(name)
	}
	return "genp" + shortStoreHash(fmt.Sprintf("%p", store))
}

// shortStoreHash renders 64-bit FNV-1a as 16 hex digits. Unlike the
// 32-bit hash this replaces, collisions stay negligible far beyond the
// number of stores a single process can hold.
func shortStoreHash(value string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(value))
	return fmt.Sprintf("%016x", h.Sum64())
}

// generatedStoreScopedToken derives the effective idempotency token for
// store from the caller's bare token. Short tokens keep the original key
// visible after a short prefix ("<store>.<token>"), which preserves
// debuggability in logs and store dumps. Valid tokens too long for the
// prefix within kernel's 1–255 printable-ASCII validation are replaced
// by a digest of store identity plus token, so a previously valid
// 255-byte caller key keeps working instead of failing validation.
// Keys kernel would already reject (empty, >255 bytes, or bytes outside
// printable ASCII 0x21–0x7e) pass through untouched so kernel rejects
// them exactly as it would without a configured store — the same
// invalid-key policy as canonicalIdempotencyKey (A4a).
func generatedStoreScopedToken(storeID, bareKey string) string {
	if !isValidIdempotencyKey(bareKey) {
		return bareKey
	}
	prefix := storeID + "."
	if len(prefix)+len(bareKey) <= 255 {
		return prefix + bareKey
	}
	sum := sha256.Sum256([]byte(prefix + bareKey))
	return prefix + hex.EncodeToString(sum[:])
}

// withGeneratedIdempotencyScope returns ctx carrying store as the resolved
// store and — when the caller supplied an idempotency token — a token
// scoped to that store. The caller's RequestScope is cloned (cancellation
// and context values preserved, unlike xctx.CloneForAsync), so the scoped
// token never leaks back into the caller's context, and a nested execution
// re-scopes from the bare token instead of stacking prefixes. When store
// is nil the outer store and its scoping are preserved untouched. The
// returned didClone reports whether the scope was actually deep-copied:
// callers that merge a cloned execution's trace back onto the caller
// must only do so then, because without a clone both contexts share one
// scope and replaying its new events would duplicate them.
func withGeneratedIdempotencyScope(ctx context.Context, store action.IdempotencyStore) (context.Context, bool) {
	if store == nil {
		return ctx, false
	}
	ctx = generatedIdempotencyStoreKey.With(ctx, store)
	bareKey, scoped := bareIdempotencyToken(ctx)
	if bareKey == "" {
		return ctx, false
	}
	storeID := generatedStoreIdentity(store)
	if scoped {
		if current, ok := generatedIdempotencyScopeKey.From(ctx); ok && current.storeID == storeID {
			return ctx, false
		}
	}
	scopedToken := generatedStoreScopedToken(storeID, bareKey)
	ctx = withIdempotencyKeyCloned(ctx, scopedToken)
	return generatedIdempotencyScopeKey.With(ctx, generatedIdempotencyScope{
		storeID:     storeID,
		bareKey:     bareKey,
		scopedToken: scopedToken,
		hasScope:    true,
	}), true
}

// withIdempotencyKeyCloned sets the idempotency key on a copy of ctx's
// RequestScope, leaving the caller's scope untouched. This is a thin
// wrapper over kernel's xctx.WithIdempotencyKeyCloned (A3, Step 5): the
// clone preserves every field including TraceEvents, cancellation, and
// context values, with only the idempotency key changed. Events recorded
// inside the execution land on the clone's deep-copied trace;
// ExecuteGeneratedProgram merges the new suffix back onto the caller's
// scope after the run (mergeTraceEventsFromClonedScope) so host
// middleware reading trace events after return sees the full ordered
// trace.
//
// Note on cross-runner parity: storage keys converge since Step 4 — the
// canonical key is derived from the bare token on both paths — so source
// and precompiled runs sharing one store deduplicate against each other.
// Token scoping here remains only to isolate kernel's shared flights per
// configured store.
func withIdempotencyKeyCloned(ctx context.Context, key string) context.Context {
	return xctx.WithIdempotencyKeyCloned(ctx, key)
}

// mergeTraceEventsFromClonedScope replays trace events recorded during a
// generated execution onto the caller's scope. clonedCtx is the context
// ExecuteGeneratedProgram ran with (its scope was deep-copied at clone
// time, so its trace is [pre-call events..., in-execution events...]);
// callerCtx is the caller's original context. The execution appended
// (cloneAppended - preCallAppended) events; when the trace ring did not
// saturate they are exactly events[preCallAppended:], and when it did
// saturate only the newest min(delta, len(events)) survive at the tail
// (older in-execution events were evicted from the clone's ring and
// are unrecoverable — the same loss the ring applies to any trace).
// The surviving suffix is replayed in order via xctx.AddTrace, which
// is generation-checked and ring-bounded by kernel, so a stale or
// pooled caller scope fails closed instead of corrupting a new
// request. Nested executions merge level by level: each
// ExecuteGeneratedProgram replays its own suffix onto its immediate
// caller, which is itself the outer execution's cloned scope, so
// events propagate outward without duplicates. This must only run
// when withGeneratedIdempotencyScope actually cloned (didClone);
// without a clone both contexts share one scope and every
// in-execution event is already visible on the caller.
func mergeTraceEventsFromClonedScope(callerCtx, clonedCtx context.Context, preCallAppended, clonedAppended uint64) {
	if clonedCtx == nil || callerCtx == nil || clonedAppended <= preCallAppended {
		return
	}
	events := xctx.TraceEventsFrom(clonedCtx)
	delta := clonedAppended - preCallAppended
	take := min(delta, uint64(len(events)))
	if take == 0 {
		return
	}
	for _, event := range events[uint64(len(events))-take:] {
		xctx.AddTrace(callerCtx, event)
	}
}
