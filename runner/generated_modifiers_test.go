package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler/secret"
)

func TestNewGeneratedModifierActionAppliesKernelMetadataAndPolicies(t *testing.T) {
	t.Parallel()
	target := action.New("test.original", func(context.Context, any) (any, error) {
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{
		{Name: "name", StringValue: "test.renamed"},
		{Name: "description", StringValue: "renamed action"},
		{Name: "tag", StringValues: []string{"alpha", "beta"}},
		{Name: "scope", StringValue: "public"},
		{Name: "status", IntValue: 201},
		{Name: "read_only"},
		{Name: "audit"},
		{Name: "debug"},
		{Name: "deprecated"},
		{Name: "timeout", DurationNanos: int64(time.Second)},
		{Name: "retry", IntValue: 2},
		{Name: "concurrency", Int32Value: 3},
		{Name: "cache", DurationNanos: int64(2 * time.Second)},
		{Name: "coalesce"},
		{Name: "dedup"},
		{Name: "idempotent"},
		{Name: "rate_limit", IntValue: 10},
		{Name: "auth"},
		{Name: "role", StringValues: []string{"admin"}},
		{Name: "perm", StringValues: []string{"write"}},
		{Name: "feature", StringValues: []string{"flag"}},
	})
	meta := modified.Describe()
	if meta == nil {
		t.Fatal("modified action has no metadata")
	}
	if meta.Name != "test.renamed" || meta.Description != "renamed action" || meta.Scope != action.ScopePublic || meta.SuccessStatus != 201 {
		t.Fatalf("metadata = %#v, want renamed action with description, public scope, and status 201", meta)
	}
	for _, wantTag := range []string{"alpha", "beta", "read_only", "audit", "debug", "deprecated"} {
		if !slices.Contains(meta.Tags, wantTag) {
			t.Fatalf("tags = %#v, missing %q", meta.Tags, wantTag)
		}
	}
	if meta.Timeout != time.Second || meta.RetryMax != 2 || meta.ConcurrencyLimit != 3 || meta.CacheTTL != 2*time.Second {
		t.Fatalf("policy metadata = timeout %s retry %d concurrency %d cache %s", meta.Timeout, meta.RetryMax, meta.ConcurrencyLimit, meta.CacheTTL)
	}
	if !meta.Coalesced || !meta.Deduplicated || !meta.Idempotency.Enabled || meta.RateLimit == "" {
		t.Fatalf("policy metadata = %#v, want coalesce, dedup, idempotency, and rate limit", meta)
	}
	if !meta.RequiresAuth || !slices.Equal(meta.RequiredRoles, []string{"admin"}) || !slices.Equal(meta.RequiredPermissions, []string{"write"}) || !slices.Equal(meta.RequiredFeatures, []string{"flag"}) {
		t.Fatalf("authorization metadata = %#v", meta)
	}
}

func TestGeneratedCircuitBreakerModifierRunsWithGraphRegistry(t *testing.T) {
	t.Parallel()
	called := false
	target := action.New("test.breaker", func(context.Context, any) (any, error) {
		called = true
		return "ok", nil
	}).Build()
	registry := action.NewCircuitBreakerRegistry()
	modified := NewGeneratedModifierActionWithRegistry(target, []GeneratedModifier{{
		Name: "circuit_breaker", StringValue: "test-shared",
	}}, registry)
	got, err := modified.DoAny(t.Context(), nil)
	if err != nil || got != "ok" || !called {
		t.Fatalf("generated breaker run = (%v, %v), target called=%t", got, err, called)
	}
}

func TestGeneratedRetryModifierUsesConfiguredPolicy(t *testing.T) {
	t.Parallel()
	attempts := 0
	target := action.New("test.retry_configured", func(context.Context, any) (any, error) {
		attempts++
		if attempts == 1 {
			return nil, xerr.Validation("not a transient failure")
		}
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{
		Name:                 "retry",
		IntValue:             1,
		RetryBackoff:         "constant",
		RetryMinBackoffNanos: int64(time.Nanosecond),
		RetryMaxBackoffNanos: int64(time.Nanosecond),
		RetryAll:             true,
	}})
	got, err := modified.DoAny(t.Context(), nil)
	if err != nil || got != "ok" || attempts != 2 {
		t.Fatalf("generated configured retry run = (%v, %v), attempts=%d; want two attempts", got, err, attempts)
	}
}

func TestGeneratedCircuitBreakerModifierUsesConfiguredThreshold(t *testing.T) {
	t.Parallel()
	calls := 0
	target := action.New("test.breaker_threshold", func(context.Context, any) (any, error) {
		calls++
		return nil, xerr.Unavailable("temporary failure")
	}).Build()
	registry := action.NewCircuitBreakerRegistry()
	modified := NewGeneratedModifierActionWithRegistry(target, []GeneratedModifier{{
		Name:                     "circuit_breaker",
		StringValue:              "configured-threshold",
		CircuitFailureThreshold:  1,
		CircuitResetTimeoutNanos: int64(time.Minute),
	}}, registry)
	if _, err := modified.DoAny(t.Context(), nil); err == nil {
		t.Fatal("first circuit breaker run unexpectedly succeeded")
	}
	if _, err := modified.DoAny(t.Context(), nil); err == nil {
		t.Fatal("open circuit breaker run unexpectedly succeeded")
	}
	if calls != 1 {
		t.Fatalf("target calls = %d, want 1: configured breaker threshold should open after the first failure", calls)
	}
}

func TestGeneratedIdempotentModifierUsesConfiguredStore(t *testing.T) {
	t.Parallel()
	// Regression: the generated :idempotent modifier used
	// builder.Idempotent(), which binds a fresh process-local memory store
	// at graph-build time and silently discards the store configured on
	// GeneratedConfig. The store must now be resolved at execution time.
	var runs atomic.Int32
	target := action.New("test.generated_idem", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierActionWithRegistry(target, []GeneratedModifier{{Name: "idempotent"}},
		action.NewCircuitBreakerRegistry())
	store := action.NewMemoryIdempotencyStore(time.Hour)

	ctx := xctx.WithIdempotencyKey(t.Context(), "generated-key")
	ctx = generatedIdempotencyStoreKey.With(ctx, store)
	for range 2 {
		if _, err := modified.DoAny(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (second call replayed from configured store)", got)
	}
	// A different explicit store must not see the entry: proves the entry
	// lives in the configured store, not in a build-time fallback.
	other := action.NewMemoryIdempotencyStore(time.Hour)
	ctx2 := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "generated-key"), other)
	if _, err := modified.DoAny(ctx2, nil); err != nil {
		t.Fatal(err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (unrelated store must not replay)", got)
	}
}

func TestGeneratedIdempotentModifierFallsBackWithoutConfiguredStore(t *testing.T) {
	t.Parallel()
	// With no store in ctx the generated modifier keeps kernel's
	// process-local default: replay still works within the process.
	var runs atomic.Int32
	target := action.New("test.generated_idem_fallback", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	ctx := xctx.WithIdempotencyKey(t.Context(), "fallback-key")
	for range 2 {
		if _, err := modified.DoAny(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (fallback memory store replays)", got)
	}
}

// plainGetSetStore is a non-coordinating IdempotencyStore used to exercise
// the delegating store's claimTable fallback path.
type plainGetSetStore struct {
	mu      sync.Mutex
	entries map[string]action.IdempotencyEntry
}

func (s *plainGetSetStore) Get(_ context.Context, key string) (action.IdempotencyEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	return entry, ok
}

func (s *plainGetSetStore) Set(_ context.Context, key string, entry action.IdempotencyEntry, _ time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]action.IdempotencyEntry)
	}
	s.entries[key] = entry
}

func TestGeneratedIdempotentPlainStoreFallback(t *testing.T) {
	t.Parallel()
	// A configured store that does not implement IdempotencyCoordinator
	// must still dedupe: the delegating store falls back to its in-process
	// claimTable and persists completion through the plain store's Set.
	// (Cross-store flight isolation is a property of the
	// ExecuteGeneratedProgram entry point and is covered there.)
	var runs atomic.Int32
	target := action.New("test.generated_idem_concurrent", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	store := &plainGetSetStore{entries: make(map[string]action.IdempotencyEntry)}
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "shared-key"), store)
	for range 2 {
		if _, err := modified.DoAny(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (plain store replays via claimTable fallback)", got)
	}
	other := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "other-key"), store)
	if _, err := modified.DoAny(other, nil); err != nil {
		t.Fatal(err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (different key executes)", got)
	}
}

func TestGeneratedIdempotentFileJournalRestartReplay(t *testing.T) {
	t.Parallel()
	// Restart durability: a fresh generated action (new delegating store,
	// new fallback) sharing only the on-disk FileJournal must replay the
	// persisted entry instead of re-executing.
	dir := t.TempDir()
	journal, err := NewFileJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	var runs atomic.Int32
	newModified := func() action.AnyAction {
		target := action.New("test.generated_idem_restart", func(_ context.Context, _ any) (any, error) {
			runs.Add(1)
			return "ok", nil
		}).Build()
		return NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})
	}
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "restart-key"), journal)
	if _, err := newModified().DoAny(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewFileJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	ctx2 := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "restart-key"), reopened)
	if _, err := newModified().DoAny(ctx2, nil); err != nil {
		t.Fatal(err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (replayed from FileJournal after restart)", got)
	}
}

func TestGeneratedIdempotentPlainStoreReleaseOnHandlerError(t *testing.T) {
	t.Parallel()
	// Error path: a failing handler must Release its claim through the
	// claimTable fallback (claimTable.release reports a token mismatch,
	// not success), so a retry with the same key can execute again.
	// A succeeding handler never reaches Release, which is how an
	// inverted polarity check here could hide.
	var runs atomic.Int32
	target := action.New("test.generated_idem_release", func(_ context.Context, _ any) (any, error) {
		if runs.Add(1) == 1 {
			return nil, errors.New("boom")
		}
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	store := &plainGetSetStore{entries: make(map[string]action.IdempotencyEntry)}
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "release-key"), store)
	if _, err := modified.DoAny(ctx, nil); err == nil {
		t.Fatal("first call error = nil, want handler error")
	}
	if _, err := modified.DoAny(ctx, nil); err != nil {
		t.Fatalf("retry after release: %v (claim was not released, retry must re-execute)", err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (failed attempt released, retry re-executed)", got)
	}
	// The successful retry completed the claim: a third call replays.
	if _, err := modified.DoAny(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (completed retry replays)", got)
	}
}

func TestGeneratedIdempotencyStoreReleaseTokenMismatch(t *testing.T) {
	t.Parallel()
	// Direct contract check for the fallback path: releasing with the
	// wrong token is a Conflict and must not drop the live claim.
	store := newGeneratedIdempotencyStore("test")
	ctx := generatedIdempotencyStoreKey.With(t.Context(), &plainGetSetStore{entries: make(map[string]action.IdempotencyEntry)})
	claim, err := store.Claim(ctx, "k", "hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if claim.State != action.IdempotencyClaimAcquired {
		t.Fatalf("claim state = %v, want acquired", claim.State)
	}
	if err := store.Release(ctx, "k", "wrong-token"); err == nil {
		t.Fatal("release with wrong token error = nil, want conflict")
	}
	if err := store.Release(ctx, "k", claim.Token); err != nil {
		t.Fatalf("release with claim token: %v", err)
	}
	// Releasing a missing claim is a no-op success.
	if err := store.Release(ctx, "k", claim.Token); err != nil {
		t.Fatalf("release of missing claim: %v", err)
	}
}

// Parity with the source runner (Step 3 / A4d): the source advisor
// refuses idempotency persistence for secret-bearing actions at compile
// time. Builder-produced graphs cannot contain secret-bearing atoms
// (codegen rejects them), but a hand-built generated graph bypasses
// codegen, so the generated :idempotent modifier carries a runtime
// guard: a request or response containing a secret.Value is rejected
// before anything is stored, with the same message shape as the source
// ban and without echoing secret content.
func TestGeneratedIdempotentRejectsSecretBearingRequest(t *testing.T) {
	t.Parallel()
	const token = "generated-secret-canary"
	var runs atomic.Int32
	target := action.New("test.generated_secret_req", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return "ok", nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	store := action.NewMemoryIdempotencyStore(time.Hour)
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "secret-req-key"), store)
	_, err := modified.DoAny(ctx, map[string]any{"api_key": secret.New(token)})
	if err == nil {
		t.Fatal("secret-bearing request error = nil, want rejection")
	}
	if !strings.Contains(err.Error(), "test.generated_secret_req") ||
		!strings.Contains(err.Error(), "secret-bearing actions cannot use idempotency persistence") {
		t.Fatalf("rejection = %q, want action name + source-parity message", err.Error())
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("rejection echoed the secret: %q", err.Error())
	}
	if got := runs.Load(); got != 0 {
		t.Fatalf("handler runs=%d, want 0 (rejected before execution)", got)
	}
	// Nothing may be persisted: a clean retry with the same key and a
	// secret-free request must execute (a stored entry would replay).
	if _, err := modified.DoAny(ctx, map[string]any{"api_key": "public"}); err != nil {
		t.Fatalf("clean retry after rejection: %v", err)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (rejected call stored nothing)", got)
	}
}

func TestGeneratedIdempotentRejectsSecretBearingResponse(t *testing.T) {
	t.Parallel()
	const token = "generated-secret-canary"
	var runs atomic.Int32
	target := action.New("test.generated_secret_res", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"token": secret.New(token)}, nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	store := action.NewMemoryIdempotencyStore(time.Hour)
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "secret-res-key"), store)
	_, err := modified.DoAny(ctx, map[string]any{"q": "x"})
	if err == nil {
		t.Fatal("secret-bearing response error = nil, want rejection")
	}
	if !strings.Contains(err.Error(), "test.generated_secret_res") ||
		!strings.Contains(err.Error(), "secret-bearing actions cannot use idempotency persistence") {
		t.Fatalf("rejection = %q, want action name + source-parity message", err.Error())
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("rejection echoed the secret: %q", err.Error())
	}
	// The handler ran (the secret only appears in its response) but the
	// response must not be persisted: a retry re-executes instead of
	// replaying a stored secret-bearing entry.
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1", got)
	}
	if _, err := modified.DoAny(ctx, map[string]any{"q": "x"}); err == nil {
		t.Fatal("retry error = nil, want rejection again (nothing replayed)")
	}
	if got := runs.Load(); got != 2 {
		t.Fatalf("handler runs=%d, want 2 (secret response was not persisted)", got)
	}
}

func TestGeneratedIdempotentStillPersistsNonSecretValues(t *testing.T) {
	t.Parallel()
	// Control: plain string/map values that merely look sensitive are
	// not secret.Value and keep the pre-existing persistence behavior.
	var runs atomic.Int32
	target := action.New("test.generated_plain", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"token": "not-a-secret-value"}, nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})

	store := action.NewMemoryIdempotencyStore(time.Hour)
	ctx := generatedIdempotencyStoreKey.With(xctx.WithIdempotencyKey(t.Context(), "plain-key"), store)
	for range 2 {
		if _, err := modified.DoAny(ctx, map[string]any{"api_key": "plain"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (non-secret values still persist and replay)", got)
	}
}

// The guard's rejection is xerr.Validation (permanent class), so
// kernel's default retry predicate must not retry it even when
// :retry is present: a secret request is rejected before the handler
// (0 runs), a secret response runs the handler exactly once.
func TestGeneratedIdempotentSecretGuardNotRetried(t *testing.T) {
	t.Parallel()
	const token = "generated-secret-canary"
	var reqRuns atomic.Int32
	reqTarget := action.New("test.generated_secret_retry_req", func(_ context.Context, _ any) (any, error) {
		reqRuns.Add(1)
		return "ok", nil
	}).Build()
	reqModified := NewGeneratedModifierAction(reqTarget, []GeneratedModifier{
		{Name: "retry", IntValue: 2},
		{Name: "idempotent"},
	})
	ctx := xctx.WithIdempotencyKey(t.Context(), "secret-retry-req-key")
	_, err := reqModified.DoAny(ctx, map[string]any{"api_key": secret.New(token)})
	if err == nil {
		t.Fatal("secret-bearing request with :retry error = nil, want rejection")
	}
	if xerr.KindFrom(err) != xerr.KindValidation {
		t.Fatalf("rejection error = %v (%T), want xerr.Validation classification", err, err)
	}
	if got := reqRuns.Load(); got != 0 {
		t.Fatalf("handler runs=%d, want 0 (rejected before handler, never retried)", got)
	}

	var resRuns atomic.Int32
	resTarget := action.New("test.generated_secret_retry_res", func(_ context.Context, _ any) (any, error) {
		resRuns.Add(1)
		return map[string]any{"token": secret.New(token)}, nil
	}).Build()
	resModified := NewGeneratedModifierAction(resTarget, []GeneratedModifier{
		{Name: "retry", IntValue: 2},
		{Name: "idempotent"},
	})
	ctx = xctx.WithIdempotencyKey(t.Context(), "secret-retry-res-key")
	_, err = resModified.DoAny(ctx, map[string]any{"q": "x"})
	if err == nil {
		t.Fatal("secret-bearing response with :retry error = nil, want rejection")
	}
	if xerr.KindFrom(err) != xerr.KindValidation {
		t.Fatalf("rejection error = %v (%T), want xerr.Validation classification", err, err)
	}
	if got := resRuns.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1 (secret response rejected once, never retried)", got)
	}
}

// Fail-closed pin: with no host store bound, the delegating store
// still persists to its process-local fallback, so the guard must
// reject secret-bearing values there too (unlike the source advisor,
// which only consumes :idempotent under a configured host store).
func TestGeneratedIdempotentSecretGuardWithoutHostStore(t *testing.T) {
	t.Parallel()
	const token = "generated-secret-canary"
	var runs atomic.Int32
	target := action.New("test.generated_secret_nostore", func(_ context.Context, _ any) (any, error) {
		runs.Add(1)
		return map[string]any{"token": secret.New(token)}, nil
	}).Build()
	modified := NewGeneratedModifierAction(target, []GeneratedModifier{{Name: "idempotent"}})
	ctx := xctx.WithIdempotencyKey(t.Context(), "secret-nostore-key")
	_, err := modified.DoAny(ctx, map[string]any{"q": "x"})
	if err == nil {
		t.Fatal("secret-bearing response without host store error = nil, want rejection")
	}
	if !strings.Contains(err.Error(), "cannot use idempotency persistence") {
		t.Fatalf("rejection = %q, want persistence-ban message", err.Error())
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("handler runs=%d, want 1", got)
	}
}
