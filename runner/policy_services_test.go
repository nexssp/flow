package runner_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xctx"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

// --- fakes -----------------------------------------------------------------

type fakeRateLimiter struct {
	mu      sync.Mutex
	keys    []string
	deny    bool
	err     error
	allowed atomic.Int32
}

func (f *fakeRateLimiter) Allow(_ context.Context, key string) (bool, error) {
	f.mu.Lock()
	f.keys = append(f.keys, key)
	f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if f.deny {
		return false, nil
	}
	f.allowed.Add(1)
	return true, nil
}

func (f *fakeRateLimiter) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

type fakeCacheLayer struct {
	mu   sync.Mutex
	m    map[string]any
	gets atomic.Int32
	sets atomic.Int32
}

func newFakeCacheLayer() *fakeCacheLayer {
	return &fakeCacheLayer{m: make(map[string]any)}
}

func (f *fakeCacheLayer) Get(_ context.Context, key string) (val any, hit bool, err error) {
	f.gets.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.m[key]
	return v, ok, nil
}

func (f *fakeCacheLayer) Set(_ context.Context, key string, val any, _ time.Duration) error {
	f.sets.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[key] = val
	return nil
}

type fakeBreakerBackend struct {
	mu        sync.Mutex
	acquires  int
	completes int
	keys      []string
	configs   []action.CircuitBreakerConfig
	deny      bool
}

func (f *fakeBreakerBackend) Acquire(_ context.Context, key string, config action.CircuitBreakerConfig) (action.CircuitBreakerPermit, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires++
	f.keys = append(f.keys, key)
	f.configs = append(f.configs, config)
	if f.deny {
		return nil, false, nil
	}
	return fakeBreakerPermit{}, true, nil
}

func (f *fakeBreakerBackend) Complete(_ context.Context, _ string, _ action.CircuitBreakerPermit, _ action.CircuitBreakerOutcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completes++
	return nil
}

type fakeBreakerPermit struct{}

func (fakeBreakerPermit) ID() string { return "fake" }

// policyTestConfig builds a Config with one counting action, "probe.hit".
func policyTestConfig(t *testing.T, hits *atomic.Int32) runner.Config {
	t.Helper()
	hit := action.New("probe.hit", func(_ context.Context, input any) (any, error) {
		hits.Add(1)
		return input, nil
	}).Build()
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "policy-services-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{hit}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	return cfg
}

func runSource(t *testing.T, cfg runner.Config, src string) (runner.Execution, error) {
	t.Helper()
	return runner.Execute(t.Context(), cfg, src, "policy.nflow", map[string]any{"v": 1})
}

// cacheKeyFor mirrors the cache middleware key derivation
// (internal/requestkey.Default: SHA-256 of the JSON payload, hex of the
// first 16 bytes) so tests can pre-seed host layers under the real key.
func cacheKeyFor(payload any) string {
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// --- source runner ---------------------------------------------------------

func TestSourceRateLimitUsesHostLimiter(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	limiter := &fakeRateLimiter{}
	cfg.RateLimiter = limiter

	execution, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=5`)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if execution.Output != "in" {
		t.Fatalf("output = %#v, want \"in\"", execution.Output)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := limiter.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit" {
		t.Fatalf("limiter keys = %v, want [probe.hit]", keys)
	}
}

func TestSourceRateLimitDeniedSkipsHandler(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.RateLimiter = &fakeRateLimiter{deny: true}

	_, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=5`)
	if err == nil {
		t.Fatal("Execute succeeded, want rate-limit rejection")
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0 (denied call must not execute)", hits.Load())
	}
}

func TestSourceRateLimitLimiterErrorIsDescriptive(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.RateLimiter = &fakeRateLimiter{err: errors.New("redis down")}

	_, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=5`)
	if err == nil || !strings.Contains(err.Error(), "rate limiter") {
		t.Fatalf("err = %v, want descriptive rate limiter error", err)
	}
}

// TestSourceHostBackedModifiersRejectParams pins the no-silent-drop
// rule for the host-consuming advisor: with a host RateLimiter or
// cache layers configured, parenthesized parameters on :rate_limit
// and :cache must be rejected by the advisor that consumes them,
// not silently dropped before the modifier table runs.
func TestSourceHostBackedModifiersRejectParams(t *testing.T) {
	t.Run("rate_limit", func(t *testing.T) {
		var hits atomic.Int32
		cfg := policyTestConfig(t, &hits)
		cfg.RateLimiter = &fakeRateLimiter{}

		_, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=10(bogus=1)`)
		if err == nil || !strings.Contains(err.Error(), "does not accept parameters") {
			t.Fatalf("err = %v, want does-not-accept-parameters rejection", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("handler hits = %d, want 0 (rejected before execution)", hits.Load())
		}
	})
	t.Run("cache", func(t *testing.T) {
		var hits atomic.Int32
		cfg := policyTestConfig(t, &hits)
		cfg.CacheLayers = []action.CacheLayer[any]{newFakeCacheLayer()}

		_, err := runSource(t, cfg, `"in" -> probe.hit :cache=1m(bogus=1)`)
		if err == nil || !strings.Contains(err.Error(), "does not accept parameters") {
			t.Fatalf("err = %v, want does-not-accept-parameters rejection", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("handler hits = %d, want 0 (rejected before execution)", hits.Load())
		}
	})
}

func TestSourceCacheUsesHostLayersWithoutDoubleExecution(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	layer := newFakeCacheLayer()
	cfg.CacheLayers = []action.CacheLayer[any]{layer}

	src := `"in" -> probe.hit :cache=1m`
	for i := range 2 {
		execution, err := runSource(t, cfg, src)
		if err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
		if execution.Output != "in" {
			t.Fatalf("run %d output = %#v, want \"in\"", i+1, execution.Output)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1 (second run must hit cache; double middleware would re-execute)", hits.Load())
	}
	if layer.sets.Load() == 0 {
		t.Fatal("host cache layer never received Set, want write-through")
	}
}

func TestSourceCircuitBreakerUsesHostBackend(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	backend := &fakeBreakerBackend{}
	cfg.CircuitBreakerBackend = backend

	_, err := runSource(t, cfg, `"in" -> probe.hit :circuit_breaker=payments`)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.acquires != 1 || backend.completes != 1 {
		t.Fatalf("backend acquires=%d completes=%d, want 1/1", backend.acquires, backend.completes)
	}
	if len(backend.keys) != 1 || backend.keys[0] != "payments" {
		t.Fatalf("backend keys = %v, want [payments]", backend.keys)
	}
}

func TestSourceCircuitBreakerBackendDenies(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.CircuitBreakerBackend = &fakeBreakerBackend{deny: true}

	_, err := runSource(t, cfg, `"in" -> probe.hit :circuit_breaker=payments`)
	if err == nil {
		t.Fatal("Execute succeeded, want circuit-open rejection")
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0", hits.Load())
	}
}

func TestSourcePoliciesUnsetKeepsLocalBehavior(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)

	// No PolicyServices: local rate limit and cache behave as before.
	// Each Execute recompiles, so the process-local cache is fresh per
	// run and the handler runs once per Execute — exactly the
	// pre-Step-1 behavior. The point here is only that unset slots
	// change nothing (no advisor, no error, no shared backend).
	for i := range 2 {
		if _, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=50 :cache=1m`); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("handler hits = %d, want 2 (fresh local cache per Execute, as before Step 1)", hits.Load())
	}
}

// --- generated (precompiled) runner ---------------------------------------

func generatedGraph(t *testing.T, hits *atomic.Int32, modifiers []runner.GeneratedModifier) (runner.GeneratedConfig, runner.GeneratedProgram) {
	t.Helper()
	target := action.New("probe.hit", func(_ context.Context, input any) (any, error) {
		hits.Add(1)
		return input, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, modifiers)
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "policy-services-generated-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{target}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("policy-generated.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	return cfg, program
}

func TestGeneratedRateLimitUsesHostLimiter(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 5}})
	limiter := &fakeRateLimiter{}
	cfg.RateLimiter = limiter

	result, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if result.Output == nil {
		t.Fatal("output is nil")
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := limiter.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit" {
		t.Fatalf("limiter keys = %v, want [probe.hit]", keys)
	}
}

func TestGeneratedRateLimitDeniedSkipsHandler(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 5}})
	cfg.RateLimiter = &fakeRateLimiter{deny: true}

	_, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("err = %v, want rate limit rejection", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0", hits.Load())
	}
}

func TestGeneratedRateLimitLocalFallbackUnchanged(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 1}})

	// Burst 1 at 1 rps: first call passes, immediate second is rejected.
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err == nil {
		t.Fatal("second call succeeded, want local bucket rejection")
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

func TestGeneratedCacheUsesHostLayers(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "cache", DurationNanos: int64(time.Minute)},
	})
	layer := newFakeCacheLayer()
	cfg.CacheLayers = []action.CacheLayer[any]{layer}

	// Pre-seed the host layer under the exact key the cache middleware
	// derives (requestkey.Default over the payload) with a sentinel the
	// handler never returns. A hit therefore proves the value came from
	// the host layer, not from the graph-local fallback.
	key := cacheKeyFor(map[string]any{"v": 1})
	layer.m[key] = "sentinel-from-host"
	result, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if result.Output != "sentinel-from-host" {
		t.Fatalf("output = %#v, want pre-seeded host value", result.Output)
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0 (host layer must serve)", hits.Load())
	}
	if layer.gets.Load() == 0 {
		t.Fatal("host cache layer Get was never called")
	}
}

func TestGeneratedCacheHostsDoNotBleed(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "cache", DurationNanos: int64(time.Minute)},
	})
	hostA := newFakeCacheLayer()
	hostB := newFakeCacheLayer()
	key := cacheKeyFor(map[string]any{"v": 1})
	hostB.m[key] = "host-b-value"

	cfgA := cfg
	cfgA.CacheLayers = []action.CacheLayer[any]{hostA}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfgA, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("host A run: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits after host A = %d, want 1", hits.Load())
	}
	if hostA.sets.Load() == 0 {
		t.Fatal("host A layer never received Set")
	}

	// Host B shares the same generated graph but has its own (empty
	// except for its own entry) layer. It must never observe host A's
	// cached value through the graph-shared local layer.
	cfgB := cfg
	cfgB.CacheLayers = []action.CacheLayer[any]{hostB}
	result, err := runner.ExecuteGeneratedProgram(t.Context(), cfgB, program, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("host B run: %v", err)
	}
	if result.Output != "host-b-value" {
		t.Fatalf("host B output = %#v, want its own layer value (cross-host bleed)", result.Output)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits after host B = %d, want still 1 (served from host B layer)", hits.Load())
	}

	// Host C has a completely empty layer. If host A's run had written
	// to the graph-shared local layer (or if host C fell through to it
	// on miss), host C would observe host A's value with no handler
	// execution. It must instead miss everywhere and execute.
	hostC := newFakeCacheLayer()
	cfgC := cfg
	cfgC.CacheLayers = []action.CacheLayer[any]{hostC}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfgC, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("host C run: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("handler hits after empty host C = %d, want 2 (no cross-host local-layer bleed)", hits.Load())
	}
	if hostC.gets.Load() == 0 || hostC.sets.Load() == 0 {
		t.Fatalf("host C layer gets=%d sets=%d, want both consulted", hostC.gets.Load(), hostC.sets.Load())
	}
}

func TestGeneratedCacheNilOnlyLayersFallBackToLocal(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "cache", DurationNanos: int64(time.Minute)},
	})
	cfg.CacheLayers = []action.CacheLayer[any]{nil, nil}

	for i := range 2 {
		if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1 (nil-only layers behave as no host layers)", hits.Load())
	}
}

func TestGeneratedDuplicateModifiersKeepPreExistingBehavior(t *testing.T) {
	// Duplicate modifiers in one generated action keep their pre-Step-1
	// meaning: both rate_limit buckets apply (second one rejects), and a
	// second circuit_breaker is a build-time error surfaced as an error
	// action (kernel's ApplyResilience rejects policies already applied
	// to the builder), never a silent drop. The codegen merge already
	// dedupes inherited-vs-callsite duplicates before they get here.
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "rate_limit", IntValue: 100},
		{Name: "rate_limit", IntValue: 1},
	})
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err == nil {
		t.Fatal("second call succeeded, want the stricter duplicate bucket to reject")
	}

	var breakerHits atomic.Int32
	_, breakerProgram := generatedGraph(t, &breakerHits, []runner.GeneratedModifier{
		{Name: "circuit_breaker", StringValue: "first", CircuitFailureThreshold: 5, CircuitResetTimeoutNanos: int64(time.Minute)},
		{Name: "circuit_breaker", StringValue: "second", CircuitFailureThreshold: 5, CircuitResetTimeoutNanos: int64(time.Minute)},
	})
	cfg2, _ := generatedGraph(t, &breakerHits, nil)
	backend := &fakeBreakerBackend{}
	cfg2.CircuitBreakerBackend = backend
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg2, breakerProgram, map[string]any{"v": 1}); err == nil || !strings.Contains(err.Error(), "circuit_breaker") {
		t.Fatalf("duplicate breaker err = %v, want descriptive circuit_breaker build error", err)
	}
	if breakerHits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0 (duplicate breaker must not execute)", breakerHits.Load())
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.keys) != 0 {
		t.Fatalf("backend keys = %v, want none (the whole action is an error action, so the backend is never consulted)", backend.keys)
	}
}

func TestGeneratedCircuitBreakerUsesHostBackend(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "circuit_breaker", StringValue: "payments"},
	})
	backend := &fakeBreakerBackend{}
	cfg.CircuitBreakerBackend = backend

	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.acquires != 1 || backend.completes != 1 {
		t.Fatalf("backend acquires=%d completes=%d, want 1/1", backend.acquires, backend.completes)
	}
	if len(backend.keys) != 1 || backend.keys[0] != "payments" {
		t.Fatalf("backend keys = %v, want [payments]", backend.keys)
	}
}

func TestGeneratedCircuitBreakerUsesHostRegistry(t *testing.T) {
	var hits atomic.Int32
	fail := atomic.Bool{}
	fail.Store(true)
	target := action.New("probe.hit", func(_ context.Context, _ any) (any, error) {
		hits.Add(1)
		if fail.Load() {
			return nil, errors.New("downstream down")
		}
		return "ok", nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{
		{Name: "circuit_breaker", StringValue: "payments", CircuitFailureThreshold: 1, CircuitResetTimeoutNanos: int64(time.Minute)},
	})
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "policy-services-generated-registry-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{target}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("policy-generated.nflow", strings.Repeat("a", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	registry := action.NewCircuitBreakerRegistry()
	cfg.CircuitBreakerRegistry = registry

	// One handler failure at threshold 1 opens the breaker in the host
	// registry. If the registry were ignored, the next acquire would be
	// allowed and the handler would run again.
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err == nil {
		t.Fatal("first call succeeded, want handler failure")
	}
	fail.Store(false)
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err == nil {
		t.Fatal("second call succeeded, want open-breaker rejection from the host registry")
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1 (open breaker must skip the handler)", hits.Load())
	}
	_, allowed, err := registry.Acquire(t.Context(), "payments", action.CircuitBreakerConfig{FailureThreshold: 1, ResetTimeout: time.Minute}.Normalized())
	if err != nil {
		t.Fatalf("registry Acquire: %v", err)
	}
	if !allowed {
		return // breaker open in the host registry, as required
	}
	t.Fatal("registry allowed acquire after threshold-1 failure, want open")
}

func TestGeneratedNestedRegistryOnlyKeepsOuterBackends(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "rate_limit", IntValue: 5}})
	limiter := &fakeRateLimiter{}
	cfg.RateLimiter = limiter
	inner := cfg
	inner.RateLimiter = nil
	inner.CircuitBreakerRegistry = action.NewCircuitBreakerRegistry()

	outer := runner.NewGeneratedModifierAction(
		action.New("probe.nested", func(ctx context.Context, _ any) (any, error) {
			_, err := runner.ExecuteGeneratedProgram(ctx, inner, program, map[string]any{"v": 1})
			return "outer-done", err
		}).Build(), nil)
	outerProgram, err := runner.NewGeneratedProgram("policy-generated.nflow", strings.Repeat("b", 64), nil, outer)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, outerProgram, map[string]any{"v": 1}); err != nil {
		t.Fatalf("outer ExecuteGeneratedProgram: %v", err)
	}
	if len(limiter.Keys()) != 1 {
		t.Fatalf("outer limiter keys = %v, want the inner registry-only execution to keep the outer limiter", limiter.Keys())
	}
}

func TestGeneratedNestedPartialOverrideKeepsOuterSlots(t *testing.T) {
	// Outer sets limiter + cache layer; inner overrides only the
	// limiter. Per-slot merge must keep the outer cache layer: the
	// inner cached call must hit the outer layer, not fall back to a
	// fresh local cache (wholesale replacement) or vice versa.
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "rate_limit", IntValue: 5},
		{Name: "cache", DurationNanos: int64(time.Minute)},
	})
	outerLimiter := &fakeRateLimiter{}
	innerLimiter := &fakeRateLimiter{}
	outerLayer := newFakeCacheLayer()
	cfg.RateLimiter = outerLimiter
	cfg.CacheLayers = []action.CacheLayer[any]{outerLayer}

	inner := cfg
	inner.RateLimiter = innerLimiter
	inner.CacheLayers = nil

	nested := runner.NewGeneratedModifierAction(
		action.New("probe.nested", func(ctx context.Context, _ any) (any, error) {
			for range 2 {
				if _, err := runner.ExecuteGeneratedProgram(ctx, inner, program, map[string]any{"v": 1}); err != nil {
					return nil, err
				}
			}
			return "nested-done", nil
		}).Build(), nil)
	nestedProgram, err := runner.NewGeneratedProgram("policy-generated.nflow", strings.Repeat("c", 64), nil, nested)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, nestedProgram, map[string]any{"v": 1}); err != nil {
		t.Fatalf("outer ExecuteGeneratedProgram: %v", err)
	}
	if len(innerLimiter.Keys()) != 2 {
		t.Fatalf("inner limiter keys = %v, want 2 calls through the overriding limiter", innerLimiter.Keys())
	}
	if len(outerLimiter.Keys()) != 0 {
		t.Fatalf("outer limiter keys = %v, want inner override to win", outerLimiter.Keys())
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1 (outer cache layer must survive the inner limiter-only override)", hits.Load())
	}
	if outerLayer.sets.Load() == 0 {
		t.Fatal("outer cache layer never received Set")
	}
}

// --- config plumbing --------------------------------------------------------

func TestRuntimeConfigFromCopiesPolicyServices(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	limiter := &fakeRateLimiter{}
	cfg.RateLimiter = limiter
	layer := newFakeCacheLayer()
	cfg.CacheLayers = []action.CacheLayer[any]{layer}
	backend := &fakeBreakerBackend{}
	cfg.CircuitBreakerBackend = backend
	registry := action.NewCircuitBreakerRegistry()
	cfg.CircuitBreakerRegistry = registry

	// Exercise the real source path: Execute routes through
	// runtimeConfigFrom, and the generated execution inside it must see
	// the host limiter through the copied PolicyServices. Deleting the
	// copy in runtimeConfigFrom fails this test.
	if _, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=5 :cache=1m :circuit_breaker=payments`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(limiter.Keys()) == 0 {
		t.Fatal("host limiter never consulted; runtimeConfigFrom copy is missing")
	}
	backend.mu.Lock()
	acquires := backend.acquires
	backend.mu.Unlock()
	if acquires == 0 {
		t.Fatal("host breaker backend never consulted; runtimeConfigFrom copy is missing")
	}
	if layer.sets.Load() == 0 {
		t.Fatal("host cache layer never received Set; runtimeConfigFrom copy is missing")
	}
}

func TestPolicyServicesReservedSlotsDoNotActivateAdvisor(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	// Reserved slots only: no advisor, no behavior change.
	cfg.HistorySink = action.HistorySinkFunc[any, any](func(context.Context, action.Record[any, any]) error {
		return nil
	})
	cfg.DrainSupervisor = action.NewDrainSupervisor()

	if _, err := runSource(t, cfg, `"in" -> probe.hit`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

// --- source validation -------------------------------------------------------

func TestSourceDuplicateModifiersRejectedWithBackends(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.RateLimiter = &fakeRateLimiter{}
	cfg.CacheLayers = []action.CacheLayer[any]{newFakeCacheLayer()}
	cfg.CircuitBreakerBackend = &fakeBreakerBackend{}

	for _, src := range []string{
		`"in" -> probe.hit :rate_limit=5 :rate_limit=6`,
		`"in" -> probe.hit :cache=1m :cache=2m`,
		`"in" -> probe.hit :circuit_breaker=a :circuit_breaker=b`,
	} {
		if _, err := runSource(t, cfg, src); err == nil || !strings.Contains(err.Error(), "not repeatable") {
			t.Fatalf("src %q err = %v, want not-repeatable rejection", src, err)
		}
	}
}

func TestSourceInvalidPolicyModifierValues(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.RateLimiter = &fakeRateLimiter{}
	cfg.CacheLayers = []action.CacheLayer[any]{newFakeCacheLayer()}

	if _, err := runSource(t, cfg, `"in" -> probe.hit :rate_limit=0`); err == nil {
		t.Fatal(":rate_limit=0 succeeded, want positive-integer rejection")
	}
	if _, err := runSource(t, cfg, `"in" -> probe.hit :cache=bad`); err == nil || !strings.Contains(err.Error(), "expected duration") {
		t.Fatalf(":cache=bad err = %v, want duration-parse rejection", err)
	}
}

func TestSourceCircuitBreakerRegistrySharedAcrossExecutions(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	registry := action.NewCircuitBreakerRegistry()
	cfg.CircuitBreakerRegistry = registry

	// Seed one failure at threshold 1 through the public registry API,
	// then prove the source runner's breaker consults the same registry:
	// the execution must be rejected without running the handler.
	config := action.CircuitBreakerConfig{FailureThreshold: 1, ResetTimeout: time.Minute}.Normalized()
	permit, allowed, err := registry.Acquire(t.Context(), "payments", config)
	if err != nil || !allowed {
		t.Fatalf("seed Acquire: allowed=%v err=%v", allowed, err)
	}
	if err := registry.Complete(t.Context(), "payments", permit, action.CircuitBreakerOutcome{Err: xerr.Validation("seed failure")}); err != nil {
		t.Fatalf("seed Complete: %v", err)
	}
	if _, err := runSource(t, cfg, `"in" -> probe.hit :circuit_breaker=payments`); err == nil {
		t.Fatal("Execute succeeded, want open-breaker rejection from the host registry")
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0", hits.Load())
	}
}

// --- Step 6: parameterized :circuit_breaker / :idempotent -------------

// TestSourceCircuitBreakerParamsReachHostBackend proves the DSL
// parameters (":circuit_breaker=payments(threshold=3, reset=10s)")
// reach the host backend's Acquire config on the source path, while
// the legacy bare/key forms keep the normalized defaults.
func TestSourceCircuitBreakerParamsReachHostBackend(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	backend := &fakeBreakerBackend{}
	cfg.CircuitBreakerBackend = backend

	if _, err := runSource(t, cfg, `"in" -> probe.hit :circuit_breaker=payments(threshold=3,reset=10s)`); err != nil {
		t.Fatalf("Execute with params: %v", err)
	}
	backend.mu.Lock()
	if len(backend.configs) != 1 {
		backend.mu.Unlock()
		t.Fatalf("backend configs = %v, want exactly one Acquire", backend.configs)
	}
	got := backend.configs[0]
	backend.mu.Unlock()
	if got.FailureThreshold != 3 || got.ResetTimeout != 10*time.Second {
		t.Fatalf("backend config = %+v, want threshold 3 / reset 10s from DSL params", got)
	}

	// Legacy form without params keeps the kernel defaults.
	if _, err := runSource(t, cfg, `"in" -> probe.hit :circuit_breaker=payments`); err != nil {
		t.Fatalf("Execute legacy: %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.configs) != 2 {
		t.Fatalf("backend configs = %v, want two Acquires", backend.configs)
	}
	legacy := backend.configs[1]
	if legacy.FailureThreshold != 5 || legacy.ResetTimeout != 30*time.Second {
		t.Fatalf("legacy backend config = %+v, want normalized defaults (5, 30s)", legacy)
	}
}

// TestGeneratedCircuitBreakerParamsReachHostBackend proves the
// precompiled path forwards the parsed DSL parameters (here carried
// on the GeneratedModifier, as codegen emits them) to the host
// backend instead of the settings-only values.
func TestGeneratedCircuitBreakerParamsReachHostBackend(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{
		Name:                     "circuit_breaker",
		StringValue:              "payments",
		CircuitFailureThreshold:  3,
		CircuitResetTimeoutNanos: int64(10 * time.Second),
	}})
	backend := &fakeBreakerBackend{}
	cfg.CircuitBreakerBackend = backend

	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.configs) != 1 {
		t.Fatalf("backend configs = %v, want exactly one Acquire", backend.configs)
	}
	got := backend.configs[0]
	if got.FailureThreshold != 3 || got.ResetTimeout != 10*time.Second {
		t.Fatalf("backend config = %+v, want threshold 3 / reset 10s from DSL params", got)
	}
	if len(backend.keys) != 1 || backend.keys[0] != "payments" {
		t.Fatalf("backend keys = %v, want [payments]", backend.keys)
	}
}

// --- Step 7: cheap modifiers + host lock/tx slots -------------------------

// fakeFencedMutex records acquisitions and can be told to deny, so
// lock tests observe the real kernel ExclusiveFenced contract
// (key "<action>:lock:<key>", lease renewal, release) without a
// distributed backend.
type fakeFencedMutex struct {
	mu        sync.Mutex
	keys      []string
	ttls      []time.Duration
	deny      bool
	acquires  int
	releases  int
	held      map[string]bool
	nextFence int64
}

func newFakeFencedMutex() *fakeFencedMutex {
	return &fakeFencedMutex{held: make(map[string]bool)}
}

func (f *fakeFencedMutex) Acquire(_ context.Context, key string, ttl time.Duration) (action.LockLease, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	f.ttls = append(f.ttls, ttl)
	if f.deny || f.held[key] {
		return action.LockLease{}, false, nil
	}
	f.held[key] = true
	f.acquires++
	f.nextFence++
	return action.LockLease{Key: key, Owner: "fake", Fence: f.nextFence}, true, nil
}

func (f *fakeFencedMutex) Renew(_ context.Context, lease action.LockLease, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held[lease.Key], nil
}

func (f *fakeFencedMutex) Release(_ context.Context, lease action.LockLease) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.held[lease.Key] {
		return false, nil
	}
	delete(f.held, lease.Key)
	f.releases++
	return true, nil
}

func (f *fakeFencedMutex) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

// fakeMutex is the plain (unfenced) host lock used to prove the
// Mutex-slot path stays on honest plain-lock semantics.
type fakeMutex struct {
	mu     sync.Mutex
	keys   []string
	held   map[string]bool
	unlock int
}

func newFakeMutex() *fakeMutex { return &fakeMutex{held: make(map[string]bool)} }

func (f *fakeMutex) TryLock(_ context.Context, key string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	if f.held[key] {
		return false, nil
	}
	f.held[key] = true
	return true, nil
}

func (f *fakeMutex) Unlock(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.held, key)
	f.unlock++
	return nil
}

func (f *fakeMutex) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

// fakeTxRunner runs the work function and records commit/rollback
// the way a real transaction runner would: fn error => rollback.
type fakeTxRunner struct {
	mu        sync.Mutex
	commits   int
	rollbacks int
}

func (f *fakeTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		f.mu.Lock()
		f.rollbacks++
		f.mu.Unlock()
		return err
	}
	f.mu.Lock()
	f.commits++
	f.mu.Unlock()
	return nil
}

func TestSourceExclusiveUsesHostFencedMutex(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	mutex := newFakeFencedMutex()
	cfg.FencedMutex = mutex
	if _, err := runSource(t, cfg, `"in" -> probe.hit :exclusive`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := mutex.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit:lock:probe.hit" {
		t.Fatalf("lock keys = %v, want [probe.hit:lock:probe.hit]", keys)
	}
	mutex.mu.Lock()
	defer mutex.mu.Unlock()
	if mutex.ttls[0] != compiler.DefaultLockTTL {
		t.Fatalf("lock ttl = %s, want compiler.DefaultLockTTL %s", mutex.ttls[0], compiler.DefaultLockTTL)
	}
	if mutex.releases != 1 {
		t.Fatalf("releases = %d, want 1 (lease released after execution)", mutex.releases)
	}
}

func TestSourceExclusiveTTLParamReachesHostMutex(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	mutex := newFakeFencedMutex()
	cfg.FencedMutex = mutex
	if _, err := runSource(t, cfg, `"in" -> probe.hit :exclusive(ttl=10s)`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	mutex.mu.Lock()
	defer mutex.mu.Unlock()
	if len(mutex.ttls) != 1 || mutex.ttls[0] != 10*time.Second {
		t.Fatalf("lock ttls = %v, want [10s] from DSL param", mutex.ttls)
	}
}

func TestSourceExclusiveUsesHostPlainMutexWhenNoFencedSlot(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	mutex := newFakeMutex()
	cfg.Mutex = mutex
	if _, err := runSource(t, cfg, `"in" -> probe.hit :exclusive`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := mutex.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit:lock:probe.hit" {
		t.Fatalf("lock keys = %v, want [probe.hit:lock:probe.hit]", keys)
	}
	mutex.mu.Lock()
	defer mutex.mu.Unlock()
	if mutex.unlock != 1 {
		t.Fatalf("unlocks = %d, want 1", mutex.unlock)
	}
}

func TestSourceLeaderUsesHostFencedMutex(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	mutex := newFakeFencedMutex()
	cfg.FencedMutex = mutex
	if _, err := runSource(t, cfg, `"in" -> probe.hit :leader`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	keys := mutex.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit:lock:global_leader" {
		t.Fatalf("lock keys = %v, want [probe.hit:lock:global_leader]", keys)
	}
}

func TestSourceExclusiveDeniedSkipsHandler(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	cfg.FencedMutex = &fakeFencedMutex{held: make(map[string]bool), deny: true}
	if _, err := runSource(t, cfg, `"in" -> probe.hit :exclusive`); err == nil {
		t.Fatal("Execute succeeded, want ErrLocked rejection")
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0 (lock denied)", hits.Load())
	}
}

func TestSourceExclusiveFallsBackToMemoryMutexWithoutSlots(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	// No lock slots at all: the kernel MemoryFencedMutex fallback
	// must run the handler exactly once (never a silent no-op).
	if _, err := runSource(t, cfg, `"in" -> probe.hit :exclusive`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

func TestSourceTransactionalRunsInsideHostTxRunner(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	tx := &fakeTxRunner{}
	cfg.TxRunner = tx
	if _, err := runSource(t, cfg, `"in" -> probe.hit :transactional`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if tx.commits != 1 || tx.rollbacks != 0 {
		t.Fatalf("commits=%d rollbacks=%d, want 1/0", tx.commits, tx.rollbacks)
	}
}

func TestSourceTransactionalWithoutTxRunnerFailsAtCompileTime(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	_, err := runSource(t, cfg, `"in" -> probe.hit :transactional`)
	if err == nil || !strings.Contains(err.Error(), "requires a host TxRunner") {
		t.Fatalf("err = %v, want missing-TxRunner compile error", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0", hits.Load())
	}
}

func TestGeneratedExclusiveUsesHostFencedMutex(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "exclusive"}})
	mutex := newFakeFencedMutex()
	cfg.FencedMutex = mutex
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := mutex.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit:lock:probe.hit" {
		t.Fatalf("lock keys = %v, want [probe.hit:lock:probe.hit]", keys)
	}
}

func TestGeneratedLeaderUsesHostPlainMutex(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "leader", LockTTLNanos: int64(5 * time.Second)}})
	mutex := newFakeMutex()
	cfg.Mutex = mutex
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	keys := mutex.Keys()
	if len(keys) != 1 || keys[0] != "probe.hit:lock:global_leader" {
		t.Fatalf("lock keys = %v, want [probe.hit:lock:global_leader]", keys)
	}
}

func TestGeneratedLockFallsBackToMemoryMutexWithoutSlots(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "exclusive"}})
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

func TestGeneratedTransactionalRunsInsideHostTxRunner(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "transactional"}})
	tx := &fakeTxRunner{}
	cfg.TxRunner = tx
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	if tx.commits != 1 || tx.rollbacks != 0 {
		t.Fatalf("commits=%d rollbacks=%d, want 1/0", tx.commits, tx.rollbacks)
	}
}

func TestGeneratedTransactionalWithoutTxRunnerFailsCall(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{{Name: "transactional"}})
	_, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err == nil || !strings.Contains(err.Error(), "requires a host TxRunner") {
		t.Fatalf("err = %v, want missing-TxRunner execution error", err)
	}
	// Permanent configuration error: a surrounding :retry must not
	// treat it as transient (xerr.Unavailable would be retried).
	if kind := xerr.KindFrom(err); kind != xerr.KindValidation {
		t.Fatalf("err kind = %q, want Validation (permanent, not retried)", kind)
	}
	if xerr.IsTransient(err) {
		t.Fatal("missing-TxRunner error is transient; a :retry would waste backoff retries on it")
	}
	if hits.Load() != 0 {
		t.Fatalf("handler hits = %d, want 0", hits.Load())
	}
}

// slowFlakyAction fails its first attempt after blocking until ctx
// cancellation (or a generous cap) and answers immediately on the
// second — the kernel Hedge test shape. Attempts count every entry.
func slowFlakyAction(name string, attempts *atomic.Int32) action.AnyAction {
	return action.New(name, func(ctx context.Context, _ any) (any, error) {
		if attempts.Add(1) == 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				return "slow-primary", nil
			}
		}
		return "hedged-fast", nil
	}).Build()
}

func TestSourceHedgeLaunchesDelayedDuplicate(t *testing.T) {
	var attempts atomic.Int32
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "hedge-source-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{slowFlakyAction("probe.slow", &attempts)}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	if _, err := runner.Execute(t.Context(), cfg, `"in" -> probe.slow :hedge=20ms`, "hedge.nflow", map[string]any{"v": 1}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2 (delayed duplicate launched)", attempts.Load())
	}
}

func TestGeneratedHedgeLaunchesDelayedDuplicate(t *testing.T) {
	var attempts atomic.Int32
	target := slowFlakyAction("probe.slow", &attempts)
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: int64(20 * time.Millisecond)}})
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "hedge-generated-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{target}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("hedge-generated.nflow", strings.Repeat("c", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2 (delayed duplicate launched)", attempts.Load())
	}
}

// TestHedgeFastPrimaryDoesNotDuplicate is the mutation-sensitive
// companion: with a delay far beyond the primary's runtime the
// hedge must not launch a second attempt. If :hedge were wired to
// run the action twice unconditionally, both hedge tests fail.
func TestHedgeFastPrimaryDoesNotDuplicate(t *testing.T) {
	var attempts atomic.Int32
	// Use an immediate handler so the primary wins long before the
	// (hour-long) hedge delay elapses.
	fast := action.New("probe.fast", func(_ context.Context, _ any) (any, error) {
		attempts.Add(1)
		return "fast", nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(fast, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: int64(time.Hour)}})
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "hedge-fast-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{fast}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("hedge-fast.nflow", strings.Repeat("d", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1 (primary finished before hedge delay)", attempts.Load())
	}
}

func TestGeneratedOnceExecutesHandlerOnce(t *testing.T) {
	var hits atomic.Int32
	target := action.New("probe.once", func(_ context.Context, input any) (any, error) {
		hits.Add(1)
		return input, nil
	}).Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "once"}})
	for range 2 {
		if _, err := graph.DoAny(t.Context(), map[string]any{"v": 1}); err != nil {
			t.Fatalf("DoAny: %v", err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1 (Once caches the first outcome)", hits.Load())
	}
}

func TestSourceOnceRunsHandlerOncePerExecution(t *testing.T) {
	var hits atomic.Int32
	cfg := policyTestConfig(t, &hits)
	if _, err := runSource(t, cfg, `"in" -> probe.hit :once`); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

// TestStep7AuthGuardsAllowAndDenyBothPaths covers the B8 matrix:
// :tenant/:role-any/:feature-any allow when the context identity
// satisfies the guard and deny (handler never runs) otherwise, on
// both the source and generated paths. Legacy :role/:feature AND
// semantics are pinned unchanged alongside.
func TestStep7AuthGuardsAllowAndDenyBothPaths(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		genName string
		genVals []string
		allow   bool
	}{
		{"tenant-allow", `"in" -> probe.hit :tenant`, "tenant", nil, true},
		{"tenant-deny", `"in" -> probe.hit :tenant`, "tenant", nil, false},
		{"role-any-one-of", `"in" -> probe.hit :role-any=admin,auditor`, "role-any", []string{"admin", "auditor"}, true},
		{"role-any-deny", `"in" -> probe.hit :role-any=admin,auditor`, "role-any", []string{"admin", "auditor"}, false},
		{"feature-any-one-of", `"in" -> probe.hit :feature-any=beta,premium`, "feature-any", []string{"beta", "premium"}, true},
		{"feature-any-deny", `"in" -> probe.hit :feature-any=beta,premium`, "feature-any", []string{"beta", "premium"}, false},
		{"legacy-role-and", `"in" -> probe.hit :role=admin,auditor`, "role", []string{"admin", "auditor"}, false},
		{"legacy-feature-and", `"in" -> probe.hit :feature=beta,premium`, "feature", []string{"beta", "premium"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.allow || strings.HasPrefix(tc.name, "legacy") {
				// Satisfying identity: tenant set, one listed role,
				// one listed feature. Legacy AND guards still deny
				// because only one of their two values is present.
				ctx = xctx.WithTenantID(ctx, "tenant-a")
				ctx = xctx.WithRoles(ctx, []string{"auditor"})
				ctx = xctx.WithFeatures(ctx, []string{"premium"})
			}
			var sourceHits atomic.Int32
			cfg := policyTestConfig(t, &sourceHits)
			_, sourceErr := runner.Execute(ctx, cfg, tc.source, "auth-step7.nflow", map[string]any{"v": 1})
			var genHits atomic.Int32
			genTarget := action.New("probe.hit", func(_ context.Context, input any) (any, error) {
				genHits.Add(1)
				return input, nil
			}).Build()
			graph := runner.NewGeneratedModifierAction(genTarget, []runner.GeneratedModifier{{Name: tc.genName, StringValues: tc.genVals}})
			genCfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
				ID:        "auth-step7-generated-test",
				Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{genTarget}}},
			}})
			if err != nil {
				t.Fatalf("BuildGeneratedConfig: %v", err)
			}
			program, err := runner.NewGeneratedProgram("auth-step7-generated.nflow", strings.Repeat("e", 64), nil, graph)
			if err != nil {
				t.Fatalf("NewGeneratedProgram: %v", err)
			}
			_, genErr := runner.ExecuteGeneratedProgram(ctx, genCfg, program, map[string]any{"v": 1})
			if tc.allow {
				if sourceErr != nil || genErr != nil {
					t.Fatalf("allow: source err=%v generated err=%v, want both nil", sourceErr, genErr)
				}
				if sourceHits.Load() != 1 || genHits.Load() != 1 {
					t.Fatalf("allow hits source=%d generated=%d, want 1/1", sourceHits.Load(), genHits.Load())
				}
				return
			}
			if sourceErr == nil || genErr == nil {
				t.Fatalf("deny: source err=%v generated err=%v, want both rejected", sourceErr, genErr)
			}
			if sourceHits.Load() != 0 || genHits.Load() != 0 {
				t.Fatalf("deny hits source=%d generated=%d, want 0/0", sourceHits.Load(), genHits.Load())
			}
		})
	}
}

// TestGeneratedHedgePreservesBuilderMetadata pins fix #3 of the
// Step 7 review round: wrapping via action.Hedge returned a fresh
// Builder carrying only the wrapper name, silently dropping the
// Description/Tags declared on the target builder before :hedge.
func TestGeneratedHedgePreservesBuilderMetadata(t *testing.T) {
	target := action.New("probe.meta", func(_ context.Context, input any) (any, error) {
		return input, nil
	}).Description("declared before hedge").Build()
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "hedge", DurationNanos: int64(time.Second)}})
	meta := graph.Describe()
	if meta == nil {
		t.Fatal("graph Describe() = nil")
	}
	if meta.Description != "declared before hedge" {
		t.Fatalf("meta.Description = %q, want %q (hedge wrap dropped builder metadata)", meta.Description, "declared before hedge")
	}
	if meta.Name != "probe.meta" {
		t.Fatalf("meta.Name = %q, want probe.meta", meta.Name)
	}
}

// TestGeneratedHedgeDoesNotDoubleApplyRateLimit pins the Step 7
// round-2 blocker: applyGeneratedHedge built builder.Build() into
// the hedged action while the same builder kept its earlier
// middlewares, so :rate_limit declared before :hedge ran twice per
// attempt — with a one-token bucket the inner copy was rejected
// and the first call failed. The hedge must wrap only the
// downstream chain (next), exactly like the source path's
// hedgedExecution, so earlier middleware runs once, outside the
// hedge.
func TestGeneratedHedgeDoesNotDoubleApplyRateLimit(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "rate_limit", IntValue: 1},
		{Name: "hedge", DurationNanos: int64(time.Hour)},
	})

	result, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v (earlier middleware applied twice inside the hedge)", err)
	}
	if result.Output == nil {
		t.Fatal("output is nil")
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

// TestGeneratedHedgeDoesNotDoubleApplyExclusive is the same pin
// for :exclusive: the inner copy used to fail acquiring the very
// lock the outer copy held (fail-fast ErrLocked), so
// :exclusive :hedge=... always errored on the generated path.
func TestGeneratedHedgeDoesNotDoubleApplyExclusive(t *testing.T) {
	var hits atomic.Int32
	cfg, program := generatedGraph(t, &hits, []runner.GeneratedModifier{
		{Name: "exclusive"},
		{Name: "hedge", DurationNanos: int64(time.Hour)},
	})

	result, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
	if err != nil {
		t.Fatalf("ExecuteGeneratedProgram: %v (earlier middleware applied twice inside the hedge)", err)
	}
	if result.Output == nil {
		t.Fatal("output is nil")
	}
	if hits.Load() != 1 {
		t.Fatalf("handler hits = %d, want 1", hits.Load())
	}
}

// blockingHitAction returns a handler that signals entry on entered
// (first call only) and blocks until release is closed, so tests can
// hold a lock while a second call arrives.
func blockingHitAction(name string, hits *atomic.Int32, entered chan<- struct{}, release <-chan struct{}) action.AnyAction {
	return action.New(name, func(ctx context.Context, input any) (any, error) {
		if hits.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
			return input, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}).Build()
}

// TestSourceExclusiveFallbackActuallySerializes strengthens the
// memory-fallback test. Source Execute recompiles per call, so
// each compilation gets its own rewrite (and fallback mutex):
// two overlapping Executes therefore do NOT exclude each other —
// cross-execution exclusivity needs a host Mutex/FencedMutex slot,
// exactly like :cache's local layer vs host layers. What the
// fallback guarantees is that the lock is installed (never a
// silent no-op): within one compilation the same built action
// excludes overlapping executions fail-fast (ErrLocked/Conflict).
func TestSourceExclusiveFallbackActuallySerializes(t *testing.T) {
	var hits atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	hit := blockingHitAction("probe.block", &hits, entered, release)
	cfg, err := runner.BuildConfig(append(native.Bundles(), compiler.Bundle{
		ID:        "policy-services-fallback-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{hit}}},
	}))
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	// Compile once, then run the same built action twice
	// concurrently: the fallback lock must keep the second out.
	compiled, err := runner.Compile(t.Context(), cfg, `"in" -> probe.block :exclusive`, "policy.nflow")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := compiled.Program.DoAny(t.Context(), map[string]any{"v": 1})
		done <- err
	}()
	<-entered
	if _, err := compiled.Program.DoAny(t.Context(), map[string]any{"v": 1}); err == nil {
		t.Fatal("second overlapping run succeeded, want lock-conflict rejection")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("handler hits while first call blocked = %d, want 1 (second call kept out)", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first run: %v", err)
	}
	// Per-compilation scoping (documented): a fresh Execute
	// recompiles and gets a fresh fallback mutex, so it runs
	// independently — host slots provide cross-execution locking.
	if _, err := runner.Execute(t.Context(), cfg, `"in" -> probe.block :exclusive`, "policy.nflow", map[string]any{"v": 1}); err != nil {
		t.Fatalf("fresh Execute after release: %v", err)
	}
}

// TestGeneratedExclusiveFallbackActuallySerializes is the generated
// counterpart: while the first call holds the per-graph fallback
// lock, a second overlapping execution fails fast with the
// lock-conflict error and never enters the handler.
func TestGeneratedExclusiveFallbackActuallySerializes(t *testing.T) {
	var hits atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	target := blockingHitAction("probe.block", &hits, entered, release)
	graph := runner.NewGeneratedModifierAction(target, []runner.GeneratedModifier{{Name: "exclusive"}})
	cfg, err := runner.BuildGeneratedConfig([]compiler.RuntimeBundle{{
		ID:        "policy-services-generated-fallback-test",
		Libraries: []action.Library{{Name: "probe", Actions: []action.AnyAction{target}}},
	}})
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	program, err := runner.NewGeneratedProgram("policy-generated.nflow", strings.Repeat("b", 64), nil, graph)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1})
		done <- err
	}()
	<-entered
	if _, err := runner.ExecuteGeneratedProgram(t.Context(), cfg, program, map[string]any{"v": 1}); err == nil {
		t.Fatal("second overlapping execution succeeded, want lock-conflict rejection")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("handler hits while first call blocked = %d, want 1 (second call kept out)", got)
	}
	select {
	case err := <-done:
		t.Fatalf("first call finished early: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first ExecuteGeneratedProgram: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("handler hits = %d, want 1 (only the lock holder ran)", got)
	}
}
