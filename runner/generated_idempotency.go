package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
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

// generatedIdempotencyStore adapts kernel idempotency to the runtime store.
//
// Coordination parity with the source runner: kernel checks
// store.(IdempotencyCoordinator) once at build time, so this type implements
// the full coordinator contract and forwards per call. When the resolved
// store coordinates claims (FileJournal, kernel memory store), Claim,
// Complete, Release, and RenewClaim delegate directly, preserving
// cross-process exclusivity. When it does not, an in-process claimTable —
// the same machinery scopedIdempotencyStore uses — provides lease exclusivity
// within this process and persists completion through Set.
//
// RenewClaim has one deliberate asymmetry: kernel's lease-renewal goroutine
// starts only when the delegating store itself implements
// IdempotencyLeaseRenewer (it always does, so the goroutine always runs) and
// stops — with a warning — on the first renewal error. A plain
// coordinator without a renewer must therefore not error here: returning a
// Conflict would spam "idempotency_lease_renewal_failed" warnings for every
// long-running handler. The in-process fallback table renews instead; if the
// handler outlives its lease the claim simply expires, exactly as it would
// with the source runner's non-renewing scoped store.
//
// Store isolation: kernel's shared flights are keyed by
// scopedIdempotencyKey(namespace, scopeHash, token) before the store is
// consulted, so store-level key rewriting cannot isolate flights across
// different configured stores. ExecuteGeneratedProgram therefore scopes the
// context idempotency token by resolved-store identity before the action
// runs (see generatedStoreScopedToken), which makes flight, storage, and
// claim keys all store-scoped consistently. Direct DoAny calls that bypass
// ExecuteGeneratedProgram keep kernel's default flight sharing; the
// generated-program entry point is the production path.
type generatedIdempotencyStore struct {
	fallback action.IdempotencyStore
	claims   claimTable
}

var (
	_ action.IdempotencyStore        = (*generatedIdempotencyStore)(nil)
	_ action.IdempotencyCoordinator  = (*generatedIdempotencyStore)(nil)
	_ action.IdempotencyLeaseRenewer = (*generatedIdempotencyStore)(nil)
)

func newGeneratedIdempotencyStore() *generatedIdempotencyStore {
	// TTL 0 selects kernel's 24h default in NewMemoryIdempotencyStore,
	// matching the per-builder store Builder.Idempotent() created before
	// this delegating store existed.
	return &generatedIdempotencyStore{fallback: action.NewMemoryIdempotencyStore(0)}
}

func (s *generatedIdempotencyStore) resolve(ctx context.Context) action.IdempotencyStore {
	if configured, ok := generatedIdempotencyStoreKey.From(ctx); ok && configured != nil {
		return configured
	}
	return s.fallback
}

func (s *generatedIdempotencyStore) Get(ctx context.Context, key string) (action.IdempotencyEntry, bool) {
	return s.resolve(ctx).Get(ctx, key)
}

func (s *generatedIdempotencyStore) Set(ctx context.Context, key string, entry action.IdempotencyEntry, ttl time.Duration) {
	s.resolve(ctx).Set(ctx, key, entry, ttl)
}

func (s *generatedIdempotencyStore) Claim(ctx context.Context, key, requestHash string, leaseTTL time.Duration) (action.IdempotencyClaim, error) {
	if err := contextErr(ctx); err != nil {
		return action.IdempotencyClaim{}, err
	}
	inner := s.resolve(ctx)
	if coordinator, ok := inner.(action.IdempotencyCoordinator); ok {
		return coordinator.Claim(ctx, key, requestHash, leaseTTL)
	}
	return s.claims.claim(time.Now(), key, requestHash, leaseTTL, "generated",
		func() (action.IdempotencyClaim, bool, error) {
			if entry, found := inner.Get(ctx, key); found {
				if entry.RequestHash != "" && entry.RequestHash != requestHash {
					return action.IdempotencyClaim{State: action.IdempotencyClaimConflict}, true, nil
				}
				return action.IdempotencyClaim{State: action.IdempotencyClaimCompleted, Entry: entry}, true, nil
			}
			return action.IdempotencyClaim{}, false, nil
		},
	)
}

func (s *generatedIdempotencyStore) Complete(ctx context.Context, key, token string, entry action.IdempotencyEntry, ttl time.Duration) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	inner := s.resolve(ctx)
	if coordinator, ok := inner.(action.IdempotencyCoordinator); ok {
		return coordinator.Complete(ctx, key, token, entry, ttl)
	}
	completed, err := s.claims.complete(time.Now(), key, token, func(claim claimRecord) error {
		if entry.RequestHash == "" {
			entry.RequestHash = claim.requestHash
		}
		inner.Set(ctx, key, entry, ttl)
		return nil
	})
	if err != nil {
		return err
	}
	if !completed {
		return xerr.Conflict("generated idempotency claim is missing or expired")
	}
	return nil
}

func (s *generatedIdempotencyStore) Release(ctx context.Context, key, token string) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	if coordinator, ok := s.resolve(ctx).(action.IdempotencyCoordinator); ok {
		return coordinator.Release(ctx, key, token)
	}
	// claimTable.release reports a token mismatch (true), not success —
	// the opposite polarity of complete/renew. A missing claim is a
	// successful no-op, matching kernel's coordinator contract.
	if s.claims.release(key, token) {
		return xerr.Conflict("generated idempotency claim token does not match")
	}
	return nil
}

func (s *generatedIdempotencyStore) RenewClaim(ctx context.Context, key, token string, leaseTTL time.Duration) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	inner := s.resolve(ctx)
	if renewer, ok := inner.(action.IdempotencyLeaseRenewer); ok {
		return renewer.RenewClaim(ctx, key, token, leaseTTL)
	}
	if _, coordinates := inner.(action.IdempotencyCoordinator); coordinates {
		// The store coordinates claims but cannot renew them. Succeed
		// silently (see the type comment): the lease expires on its own
		// and a later Complete fails closed with a Conflict.
		return nil
	}
	if !s.claims.renew(time.Now(), key, token, leaseTTL) {
		return xerr.Conflict("generated idempotency claim is missing or expired")
	}
	return nil
}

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
// Keys kernel would already reject (>255 bytes, or bytes outside
// printable ASCII 0x21–0x7e) pass through untouched so kernel rejects
// them exactly as it would without a configured store.
func generatedStoreScopedToken(storeID, bareKey string) string {
	if len(bareKey) > 255 || !isPrintableASCIIKey(bareKey) {
		return bareKey
	}
	prefix := storeID + "."
	if len(prefix)+len(bareKey) <= 255 {
		return prefix + bareKey
	}
	sum := sha256.Sum256([]byte(prefix + bareKey))
	return prefix + hex.EncodeToString(sum[:])
}

// isPrintableASCIIKey mirrors kernel's validateIdempotencyKey byte range
// (action/idempotency.go) so scoping never launders an invalid key into
// a valid digest token.
func isPrintableASCIIKey(key string) bool {
	for i := range len(key) {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// bareIdempotencyToken returns the caller's unscoped token and the scope
// that produced the current token, if this execution tree scoped it.
func bareIdempotencyToken(ctx context.Context) (string, generatedIdempotencyScope, bool) {
	token := xctx.IdempotencyKeyFrom(ctx)
	if scope, ok := generatedIdempotencyScopeKey.From(ctx); ok && scope.hasScope && token == scope.scopedToken {
		return scope.bareKey, scope, true
	}
	// No recorded scope, or code inside the execution replaced the token
	// with xctx.WithIdempotencyKey: the current token is the bare key.
	return token, generatedIdempotencyScope{}, false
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
	bareKey, _, scoped := bareIdempotencyToken(ctx)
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
// Note on cross-runner parity: precompiled executions scope tokens with
// a genf/genp prefix while the source runner keys through
// scopedIdempotencyStore, so source and precompiled runs sharing one
// FileJournal do not deduplicate against each other. That separation
// predates this scoping (the key derivations always differed).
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
