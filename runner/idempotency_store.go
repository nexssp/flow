package runner

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"
)

// canonicalIdempotencyKeyVersion prefixes every canonical Flow idempotency
// storage key. Step 4 (A1) deliberately breaks the pre-v2 storage keys:
// entries written by older versions are unreachable and simply expire,
// because dual-read would keep two key derivations alive indefinitely.
const canonicalIdempotencyKeyVersion = "v2:"

// idempotencyStoreKeyFunc derives the storage key for one store call. The
// merged store below is parametrized by the resolver (which inner store
// backs this call) and this key function (how the caller-visible kernel key
// maps to the canonical storage key); both runner paths share the claim
// state machine and differ only in these two functions.
type idempotencyStoreKeyFunc func(ctx context.Context, kernelKey string) string

// scopedIdempotencyStore is the single internal store behind both the
// source runner (:idempotent via runnerAtomAdvisor) and precompiled
// programs (generated :idempotent via NewGeneratedModifierActionWithRegistry).
// It always implements the full coordinator + lease-renewer contract,
// because kernel checks those interfaces once at build time: the generated
// path cannot know the per-execution store in advance, and the source path
// gains the same uniform behavior.
//
// Claim/Complete/Release delegate to the resolved inner store when it
// coordinates claims (FileJournal, kernel memory store), preserving
// cross-process exclusivity. Otherwise an in-process claimTable provides
// lease exclusivity within this process and persists completion through Set.
//
// Renewal policy is uniform (A4c): a coordinator without a renewer renews
// as a silent no-op success — the lease expires on its own and a later
// Complete fails closed with a Conflict. Returning an error there would
// make kernel's renewal goroutine warn on every long-running handler.
type scopedIdempotencyStore struct {
	resolve func(ctx context.Context) action.IdempotencyStore
	keyFn   idempotencyStoreKeyFunc
	claims  claimTable
	// fallback serves the generated path when an execution carries no
	// configured store. The source path always resolves its fixed inner
	// store and leaves this nil.
	fallback action.IdempotencyStore
}

var (
	_ action.IdempotencyStore        = (*scopedIdempotencyStore)(nil)
	_ action.IdempotencyCoordinator  = (*scopedIdempotencyStore)(nil)
	_ action.IdempotencyLeaseRenewer = (*scopedIdempotencyStore)(nil)
)

// newSourceIdempotencyStore adapts a host-configured store for the source
// runner. The callsite scope is the static step name
// ("<pos>|<atom name>"); the per-occurrence step identity installed by
// runnerStepMiddleware refines it per execution.
func newSourceIdempotencyStore(inner action.IdempotencyStore, scope string) action.IdempotencyStore {
	return &scopedIdempotencyStore{
		resolve: func(context.Context) action.IdempotencyStore { return inner },
		keyFn: func(ctx context.Context, _ string) string {
			step, _ := stepIdentityContextKey.From(ctx)
			if step == "" {
				step = scope
			}
			bare, _ := bareIdempotencyToken(ctx)
			return canonicalIdempotencyKey(step, bare, xctx.IdempotencyScopeHashFrom(ctx))
		},
	}
}

// newGeneratedIdempotencyStore adapts the context-resolved store for
// precompiled programs. The graph is built once at init, before any
// execution context exists, so the store is resolved per call and the
// fallback serves executions without a configured store. Each
// :idempotent modifier gets its OWN store instance bound to its callsite:
// the key function reads only this instance's callsite — never an ambient
// step identity an outer step may have installed — and when no callsite
// was recorded (hand-built graphs, pipeline-inherited modifiers) it falls
// back to kernel's key, which already carries namespace, scope hash, and
// the store-scoped token. Sharing one instance across actions would
// collapse those isolations.
func newGeneratedIdempotencyStore(callsite string) *scopedIdempotencyStore {
	// The closures capture store itself; declare it first, then fill it.
	var store *scopedIdempotencyStore
	store = &scopedIdempotencyStore{
		// TTL 0 selects kernel's 24h default in NewMemoryIdempotencyStore,
		// matching the per-builder store Builder.Idempotent() created before
		// this delegating store existed.
		resolve: func(ctx context.Context) action.IdempotencyStore {
			if configured, ok := generatedIdempotencyStoreKey.From(ctx); ok && configured != nil {
				return configured
			}
			return store.fallback
		},
		keyFn: func(ctx context.Context, kernelKey string) string {
			if callsite == "" {
				return kernelKey
			}
			step, _ := stepIdentityContextKey.From(ctx)
			bare, _ := bareIdempotencyToken(ctx)
			return canonicalIdempotencyKey(step, bare, xctx.IdempotencyScopeHashFrom(ctx))
		},
		fallback: action.NewMemoryIdempotencyStore(0),
	}
	return store
}

// canonicalIdempotencyKey is the one canonical storage-key derivation for
// Flow idempotency (SSOT, A1): a version-prefixed digest of the
// length-prefixed (step, bare key, scope hash) parts. Identical .nflow
// sources derive identical keys through the source runner and precompiled
// programs, so both paths deduplicate against one shared store.
//
// Kernel hands the store its own derived key ("kernel:idempotency:v2:…"
// over namespace, scope hash, and token), which differs per path: the
// generated path scopes the token per store before kernel derives. The
// canonical derivation therefore recovers the caller's bare token from
// the context (bareIdempotencyToken) and the scope hash from the context
// (xctx.IdempotencyScopeHashFrom — the same fingerprint kernel mixes into
// its key: tenant, user, roles, permissions, features), and ignores the
// kernel key, which is what makes the two paths converge without dropping
// cross-scope isolation.
//
// Invalid-key policy (A4a): a bare key kernel would reject — empty, longer
// than 255 bytes, or bytes outside printable ASCII 0x21–0x7e — passes
// through untouched on both paths, so kernel's own validation rejects it
// exactly as it would without Flow scoping. (Kernel validates the token
// before deriving its storage key, so an invalid key normally never reaches
// the store; the pass-through keeps that guarantee structural rather than
// incidental.) Valid keys always produce a valid 67-byte kernel key.
func canonicalIdempotencyKey(step, bareKey string, scopeHash [32]byte) string {
	if !isValidIdempotencyKey(bareKey) {
		return bareKey
	}
	h := sha256.New()
	for _, part := range []string{step, bareKey} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(part))
	}
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(scopeHash)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(scopeHash[:])
	return canonicalIdempotencyKeyVersion + hex.EncodeToString(h.Sum(nil))
}

// CanonicalIdempotencyKeyForTest exposes canonicalIdempotencyKey to tests
// and hosts that need to reason about Flow storage keys (for example,
// pre-seeding or inspecting a shared store). It is not part of the
// execution path.
func CanonicalIdempotencyKeyForTest(step, bareKey string, scopeHash [32]byte) string {
	return canonicalIdempotencyKey(step, bareKey, scopeHash)
}

// isValidIdempotencyKey mirrors kernel's validateIdempotencyKey
// (action/idempotency.go): 1–255 bytes of printable ASCII without
// whitespace. Kernel stays the validation SSOT; this predicate only
// decides canonicalization vs pass-through.
func isValidIdempotencyKey(key string) bool {
	if key == "" || len(key) > 255 {
		return false
	}
	for i := range len(key) {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// generatedStepIdentityMiddleware installs the per-occurrence step identity
// for a generated :idempotent callsite, reusing the source runner's
// machinery (durableCountersContextKey + stepIdentityContextKey) so both
// paths derive the same canonical key for the same .nflow source. It runs
// outside the idempotency boundary (UseFirst), like runnerStepMiddleware,
// and deliberately does not journal: generated programs journal through
// their own static-leaf machinery, and durable step names there must not
// change in this step.
func generatedStepIdentityMiddleware(callsite string) action.Middleware[any, any] {
	return func(next action.Fn[any, any]) action.Fn[any, any] {
		return func(ctx context.Context, req any) (any, error) {
			ctx, counters := ensureStepCounters(ctx)
			stepName := callsite + "#" + itoaUint64(counters.next(callsite))
			return next(stepIdentityContextKey.With(ctx, stepName), req)
		}
	}
}

func itoaUint64(value uint64) string {
	if value == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[pos:])
}

// ensureStepCounters returns the execution's step counters, allocating and
// binding them into ctx when absent. Binding matters: a counter allocated
// per invocation and discarded would restart every callsite at #0,
// collapsing distinct occurrences onto one step identity. Both entry
// points (Execute, ExecuteGeneratedProgram) pre-bind counters when a
// journal or idempotency store is configured; direct DoAny calls rely on
// this allocation, and the bound context carries the shared counters to
// every nested invocation of the same execution.
func ensureStepCounters(ctx context.Context) (context.Context, *durableStepCounters) {
	if counters, ok := durableCountersContextKey.From(ctx); ok && counters != nil {
		return ctx, counters
	}
	counters := &durableStepCounters{}
	return durableCountersContextKey.With(ctx, counters), counters
}

// bareIdempotencyToken returns the caller's unscoped token and whether this
// execution tree scoped it for a store.
func bareIdempotencyToken(ctx context.Context) (string, bool) {
	token := xctx.IdempotencyKeyFrom(ctx)
	if scope, ok := generatedIdempotencyScopeKey.From(ctx); ok && scope.hasScope && token == scope.scopedToken {
		return scope.bareKey, true
	}
	// No recorded scope, or code inside the execution replaced the token
	// with xctx.WithIdempotencyKey: the current token is the bare key.
	return token, false
}

func (s *scopedIdempotencyStore) Get(ctx context.Context, key string) (action.IdempotencyEntry, bool) {
	return s.resolve(ctx).Get(ctx, s.keyFn(ctx, key))
}

func (s *scopedIdempotencyStore) Set(ctx context.Context, key string, entry action.IdempotencyEntry, ttl time.Duration) {
	s.resolve(ctx).Set(ctx, s.keyFn(ctx, key), entry, ttl)
}

func (s *scopedIdempotencyStore) Claim(ctx context.Context, key, requestHash string, leaseTTL time.Duration) (action.IdempotencyClaim, error) {
	if err := contextErr(ctx); err != nil {
		return action.IdempotencyClaim{}, err
	}
	inner := s.resolve(ctx)
	namespaced := s.keyFn(ctx, key)
	if coordinator, ok := inner.(action.IdempotencyCoordinator); ok {
		return coordinator.Claim(ctx, namespaced, requestHash, leaseTTL)
	}
	return s.claims.claim(time.Now(), namespaced, requestHash, leaseTTL, "scoped",
		func() (action.IdempotencyClaim, bool, error) {
			if entry, found := inner.Get(ctx, namespaced); found {
				if entry.RequestHash != "" && entry.RequestHash != requestHash {
					return action.IdempotencyClaim{State: action.IdempotencyClaimConflict}, true, nil
				}
				return action.IdempotencyClaim{State: action.IdempotencyClaimCompleted, Entry: entry}, true, nil
			}
			return action.IdempotencyClaim{}, false, nil
		},
	)
}

func (s *scopedIdempotencyStore) Complete(ctx context.Context, key, token string, entry action.IdempotencyEntry, ttl time.Duration) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	inner := s.resolve(ctx)
	namespaced := s.keyFn(ctx, key)
	if coordinator, ok := inner.(action.IdempotencyCoordinator); ok {
		return coordinator.Complete(ctx, namespaced, token, entry, ttl)
	}
	completed, err := s.claims.complete(time.Now(), namespaced, token, func(claim claimRecord) error {
		if entry.RequestHash == "" {
			entry.RequestHash = claim.requestHash
		}
		inner.Set(ctx, namespaced, entry, ttl)
		return nil
	})
	if err != nil {
		return err
	}
	if !completed {
		return xerr.Conflict("idempotency claim is missing or expired")
	}
	return nil
}

func (s *scopedIdempotencyStore) Release(ctx context.Context, key, token string) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	namespaced := s.keyFn(ctx, key)
	if coordinator, ok := s.resolve(ctx).(action.IdempotencyCoordinator); ok {
		return coordinator.Release(ctx, namespaced, token)
	}
	// claimTable.release reports a token mismatch (true), not success —
	// the opposite polarity of complete/renew. A missing claim is a
	// successful no-op, matching kernel's coordinator contract.
	if s.claims.release(namespaced, token) {
		return xerr.Conflict("idempotency claim token does not match")
	}
	return nil
}

func (s *scopedIdempotencyStore) RenewClaim(ctx context.Context, key, token string, leaseTTL time.Duration) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	inner := s.resolve(ctx)
	if renewer, ok := inner.(action.IdempotencyLeaseRenewer); ok {
		return renewer.RenewClaim(ctx, s.keyFn(ctx, key), token, leaseTTL)
	}
	if _, coordinates := inner.(action.IdempotencyCoordinator); coordinates {
		// The store coordinates claims but cannot renew them. Succeed
		// silently (see the type comment): the lease expires on its own
		// and a later Complete fails closed with a Conflict.
		return nil
	}
	if !s.claims.renew(time.Now(), s.keyFn(ctx, key), token, leaseTTL) {
		return xerr.Conflict("idempotency claim is missing or expired")
	}
	return nil
}
