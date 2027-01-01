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
