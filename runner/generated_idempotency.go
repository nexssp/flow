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
// is nil the outer store and its scoping are preserved untouched.
func withGeneratedIdempotencyScope(ctx context.Context, store action.IdempotencyStore) context.Context {
	if store == nil {
		return ctx
	}
	ctx = generatedIdempotencyStoreKey.With(ctx, store)
	bareKey, scoped := bareIdempotencyToken(ctx)
	if bareKey == "" {
		return ctx
	}
	storeID := generatedStoreIdentity(store)
	if scoped {
		if current, ok := generatedIdempotencyScopeKey.From(ctx); ok && current.storeID == storeID {
			return ctx
		}
	}
	scopedToken := generatedStoreScopedToken(storeID, bareKey)
	ctx = withIdempotencyKeyCloned(ctx, scopedToken)
	return generatedIdempotencyScopeKey.With(ctx, generatedIdempotencyScope{
		storeID:     storeID,
		bareKey:     bareKey,
		scopedToken: scopedToken,
		hasScope:    true,
	})
}

// withIdempotencyKeyCloned sets the idempotency key on a copy of ctx's
// RequestScope, leaving the caller's scope untouched. Context values and
// cancellation are preserved: the clone is bound over the same parent
// chain, only the mutable scope is replaced. The copy goes through
// xctx.SnapshotFrom, which carries every identity and authorization
// field of kernel v1.4.0's RequestScope; the one deliberate omission is
// TraceEvents — events recorded inside the execution stay on the clone
// (the caller keeps its own pre-call events), so host middleware that
// reads trace events after ExecuteGeneratedProgram returns will not see
// in-execution events.
//
// Note on cross-runner parity: storage keys converge since Step 4 — the
// canonical key is derived from the bare token on both paths — so source
// and precompiled runs sharing one store deduplicate against each other.
// Token scoping here remains only to isolate kernel's shared flights per
// configured store.
func withIdempotencyKeyCloned(ctx context.Context, key string) context.Context {
	snapshot := xctx.SnapshotFrom(ctx)
	if !snapshot.Present {
		return xctx.WithIdempotencyKey(ctx, key)
	}
	clone := &xctx.RequestScope{
		RequestID:      snapshot.RequestID,
		IdempotencyKey: key,
		TraceID:        snapshot.TraceID,
		SpanID:         snapshot.SpanID,
		Endpoint:       snapshot.Endpoint,
		UserID:         snapshot.UserID,
		TenantID:       snapshot.TenantID,
		Role:           snapshot.Role,
		ClientIP:       snapshot.ClientIP,
		Roles:          snapshot.Roles,
		Permissions:    snapshot.Permissions,
		Features:       snapshot.Features,
	}
	ctx = xctx.WithScope(ctx, clone)
	// WithScope bound the clone; WithIdempotencyKey is now a no-op rewrite
	// of the same value through the sanctioned accessor. It also covers
	// the (currently impossible) generation-mismatch path.
	return xctx.WithIdempotencyKey(ctx, key)
}
